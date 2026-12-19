//go:build windows

package platform

import (
	"encoding/binary"
	"math"
	"sync"
	"syscall"
	"unsafe"
)

const (
	sndSync      = 0x0000
	sndAsync     = 0x0001
	sndNoDefault = 0x0002
	sndMemory    = 0x0004
)

var (
	modWinmm      = syscall.NewLazyDLL("winmm.dll")
	procPlaySound = modWinmm.NewProc("PlaySoundW")

	soundMu       sync.Mutex
	cachedSounds  = make(map[string][]byte)
	activeWAVBuf  []byte // keeps GC from collecting the buffer while SND_ASYNC plays
)

// buildWaterDropWAV synthesizes a realistic resonant water-drop ("plip/bloop") PCM WAV in memory
// using a Minnaert-bubble upward pitch sweep plus a delicate secondary ripple.
func buildWaterDropWAV(variant string) []byte {
	const sampleRate = 44100
	durationSec := 0.28
	if variant == "double_drop" {
		durationSec = 0.44
	} else if variant == "soft_chime" {
		durationSec = 0.36
	}
	numSamples := int(float64(sampleRate) * durationSec)
	pcm := make([]int16, numSamples)

	renderDrop := func(startSec, durSec, fStart, fEnd, amp float64) {
		startIdx := int(startSec * sampleRate)
		n := int(durSec * sampleRate)
		phase1 := 0.0
		phase2 := 0.0
		for i := 0; i < n && startIdx+i < numSamples; i++ {
			t := float64(i) / float64(sampleRate)
			u := t / durSec

			// Upward exponential frequency sweep characteristic of a water droplet bubble
			freq := fStart * math.Pow(fEnd/fStart, math.Pow(u, 0.72))
			phase1 += 2.0 * math.Pi * freq / float64(sampleRate)
			phase2 += 2.0 * math.Pi * (freq * 2.02) / float64(sampleRate)

			// Crisp 4ms attack + smooth exponential decay
			attack := math.Min(1.0, t/0.004)
			decay := math.Exp(-t * 28.0)
			env := attack * decay

			sample := (math.Sin(phase1)*0.86 + math.Sin(phase2)*0.14) * env * amp
			val := int(pcm[startIdx+i]) + int(sample*32767.0)
			if val > 32767 {
				val = 32767
			} else if val < -32768 {
				val = -32768
			}
			pcm[startIdx+i] = int16(val)
		}
	}

	switch variant {
	case "double_drop":
		renderDrop(0.00, 0.14, 520, 1480, 0.58)
		renderDrop(0.15, 0.17, 660, 1780, 0.52)
	case "soft_chime":
		renderDrop(0.00, 0.22, 620, 1240, 0.45)
		renderDrop(0.10, 0.22, 880, 1760, 0.35)
	default: // "water_drop"
		// Primary droplet resonance + subtle micro-ripple echo
		renderDrop(0.00, 0.14, 540, 1520, 0.62)
		renderDrop(0.095, 0.12, 780, 1860, 0.22)
	}

	dataSize := numSamples * 2
	wav := make([]byte, 44+dataSize)
	copy(wav[0:4], "RIFF")
	binary.LittleEndian.PutUint32(wav[4:8], uint32(36+dataSize))
	copy(wav[8:12], "WAVE")
	copy(wav[12:16], "fmt ")
	binary.LittleEndian.PutUint32(wav[16:20], 16)         // PCM chunk size
	binary.LittleEndian.PutUint16(wav[20:22], 1)          // PCM format
	binary.LittleEndian.PutUint16(wav[22:24], 1)          // Mono
	binary.LittleEndian.PutUint32(wav[24:28], sampleRate) // Sample rate
	binary.LittleEndian.PutUint32(wav[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(wav[32:34], 2) // Block align
	binary.LittleEndian.PutUint16(wav[34:36], 16)
	copy(wav[36:40], "data")
	binary.LittleEndian.PutUint32(wav[40:44], uint32(dataSize))
	for i, s := range pcm {
		binary.LittleEndian.PutUint16(wav[44+i*2:46+i*2], uint16(s))
	}
	return wav
}

// PlaySoundEffect plays a synthesized sound effect ("water_drop", "double_drop", or "soft_chime")
// asynchronously via Windows winmm.dll without spawning any external process.
func PlaySoundEffect(name string) error {
	if name == "" {
		name = "water_drop"
	}
	soundMu.Lock()
	wav, ok := cachedSounds[name]
	if !ok {
		wav = buildWaterDropWAV(name)
		cachedSounds[name] = wav
	}
	// Pin buffer in package global so GC cannot move/free it during async playback.
	activeWAVBuf = wav
	ptr := unsafe.Pointer(&activeWAVBuf[0])
	soundMu.Unlock()

	r, _, err := procPlaySound.Call(
		uintptr(ptr),
		0,
		uintptr(sndMemory|sndAsync|sndNoDefault),
	)
	if r == 0 && err != nil && err != syscall.Errno(0) {
		return err
	}
	return nil
}
