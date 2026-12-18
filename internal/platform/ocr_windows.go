//go:build windows

package platform

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// OCRLine is a single line of text recognized from a screen/window capture with physical coordinates and 2D region.
type OCRLine struct {
	Text   string `json:"text"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Region string `json:"region,omitempty"`
}

// OCRResult holds the theme and spatially tagged OCR lines for a captured image.
type OCRResult struct {
	Theme string    `json:"theme"`
	Lines []OCRLine `json:"lines"`
}

type ocrWorker struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
}

var globalOCR = &ocrWorker{}

const ocrWorkerScript = `
$ErrorActionPreference = 'SilentlyContinue'
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8
[Console]::InputEncoding = [System.Text.Encoding]::UTF8
$OutputEncoding = [System.Text.Encoding]::UTF8
Add-Type -AssemblyName System.Drawing
Add-Type -AssemblyName System.Runtime.WindowsRuntime

$asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`" + `1'
})[0]
function Await($WinRtTask, $ResultType) {
    $asTask = $asTaskGeneric.MakeGenericMethod($ResultType)
    $netTask = $asTask.Invoke($null, @($WinRtTask))
    $netTask.Wait(-1) | Out-Null
    $netTask.Result
}

[Windows.Storage.StorageFile, Windows.Storage, ContentType=WindowsRuntime] | Out-Null
[Windows.Storage.Streams.IRandomAccessStream, Windows.Storage.Streams, ContentType=WindowsRuntime] | Out-Null
[Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics.Imaging, ContentType=WindowsRuntime] | Out-Null
[Windows.Graphics.Imaging.SoftwareBitmap, Windows.Graphics.Imaging, ContentType=WindowsRuntime] | Out-Null
[Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType=WindowsRuntime] | Out-Null
[Windows.Media.Ocr.OcrResult, Windows.Foundation, ContentType=WindowsRuntime] | Out-Null

$engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
if ($null -eq $engine) {
    $langs = [Windows.Media.Ocr.OcrEngine]::AvailableRecognizerLanguages
    if ($langs.Count -gt 0) {
        $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage($langs[0])
    }
}

[Console]::Out.WriteLine("OCR_READY")
[Console]::Out.Flush()

while ($true) {
    $imgPath = [Console]::In.ReadLine()
    if ($null -eq $imgPath) { break }
    $imgPath = $imgPath.Trim()
    if ($imgPath -eq "") { continue }
    $theme = "light"
    $scaleFactor = 1.0
    $enhPath = ""
    $w = 1; $h = 1
    try {
        $srcBmp = [System.Drawing.Bitmap]::FromFile($imgPath)
        $w = $srcBmp.Width; $h = $srcBmp.Height
        $lumSum = 0.0; $samples = 0
        for ($sy = 80; $sy -lt ($h - 30); $sy += 48) {
            for ($sx = 60; $sx -lt ($w - 30); $sx += 64) {
                $px = $srcBmp.GetPixel($sx, $sy)
                $lumSum += (0.299 * $px.R + 0.587 * $px.G + 0.114 * $px.B)
                $samples++
            }
        }
        if ($samples -gt 0 -and ($lumSum / $samples) -lt 95.0) {
            $theme = "dark"
            $scaleFactor = 2.0
            $enhPath = $imgPath + ".enh.png"
            $dstBmp = New-Object System.Drawing.Bitmap(($w * 2), ($h * 2))
            $g = [System.Drawing.Graphics]::FromImage($dstBmp)
            $g.InterpolationMode = [System.Drawing.Drawing2D.InterpolationMode]::HighQualityBicubic
            $cm = New-Object System.Drawing.Imaging.ColorMatrix
            $cm.Matrix00 = -1.25; $cm.Matrix11 = -1.25; $cm.Matrix22 = -1.25
            $cm.Matrix40 = 1.12;  $cm.Matrix41 = 1.12;  $cm.Matrix42 = 1.12
            $ia = New-Object System.Drawing.Imaging.ImageAttributes
            $ia.SetColorMatrix($cm)
            $g.DrawImage($srcBmp, (New-Object System.Drawing.Rectangle(0, 0, ($w * 2), ($h * 2))), 0, 0, $w, $h, [System.Drawing.GraphicsUnit]::Pixel, $ia)
            $g.Dispose()
            $dstBmp.Save($enhPath, [System.Drawing.Imaging.ImageFormat]::Png)
            $dstBmp.Dispose()
            $targetPath = $enhPath
        } else {
            $targetPath = $imgPath
        }
        $srcBmp.Dispose()

        $file = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync($targetPath)) ([Windows.Storage.StorageFile])
        $stream = Await ($file.OpenAsync([Windows.Storage.FileAccessMode]::Read)) ([Windows.Storage.Streams.IRandomAccessStream])
        $decoder = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
        $sbmp = Await ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
        $res = Await ($engine.RecognizeAsync($sbmp)) ([Windows.Media.Ocr.OcrResult])
        $stream.Dispose()

        $items = @()
        foreach ($line in $res.Lines) {
            $minX = 999999.0; $minY = 999999.0; $maxX = 0.0; $maxY = 0.0
            foreach ($wd in $line.Words) {
                $r = $wd.BoundingRect
                if ($r.X -lt $minX) { $minX = $r.X }
                if ($r.Y -lt $minY) { $minY = $r.Y }
                if (($r.X + $r.Width) -gt $maxX) { $maxX = $r.X + $r.Width }
                if (($r.Y + $r.Height) -gt $maxY) { $maxY = $r.Y + $r.Height }
            }
            $cx = (($minX + $maxX) / 2.0) / $scaleFactor
            $cy = (($minY + $maxY) / 2.0) / $scaleFactor
            $col = if ($cx -lt ($w * 0.33)) { "left" } elseif ($cx -gt ($w * 0.67)) { "right" } else { "center" }
            $row = if ($cy -lt ($h * 0.25)) { "top" } elseif ($cy -gt ($h * 0.78)) { "bottom" } else { "mid" }
            $items += [PSCustomObject]@{ text = $line.Text; x = $cx; y = $cy; region = ($row + "-" + $col) }
        }
        $payload = [PSCustomObject]@{ theme = $theme; lines = $items }
        [Console]::Out.WriteLine(($payload | ConvertTo-Json -Compress -Depth 4))
    } catch {
        [Console]::Out.WriteLine('{"theme":"unknown","lines":[]}')
    } finally {
        if ($enhPath -ne "") { Remove-Item $enhPath -ErrorAction SilentlyContinue }
        [Console]::Out.Flush()
    }
}
`

func (w *ocrWorker) ensureLocked() error {
	if w.cmd != nil && w.cmd.Process != nil && w.cmd.ProcessState == nil {
		return nil
	}
	w.closeLocked()
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ocrWorkerScript)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	br := bufio.NewReaderSize(stdout, 512*1024)
	readyCh := make(chan error, 1)
	go func() {
		line, rerr := br.ReadString('\n')
		if rerr != nil {
			readyCh <- rerr
			return
		}
		if !strings.Contains(line, "OCR_READY") {
			readyCh <- fmt.Errorf("unexpected ocr worker banner: %s", strings.TrimSpace(line))
			return
		}
		readyCh <- nil
	}()
	select {
	case err := <-readyCh:
		if err != nil {
			_ = cmd.Process.Kill()
			return err
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		return fmt.Errorf("ocr worker startup timed out")
	}
	w.cmd = cmd
	w.stdin = stdin
	w.stdout = br
	return nil
}

func (w *ocrWorker) closeLocked() {
	if w.stdin != nil {
		_ = w.stdin.Close()
		w.stdin = nil
	}
	if w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
		_, _ = w.cmd.Process.Wait()
	}
	w.cmd = nil
	w.stdout = nil
}

type rawOCRPayload struct {
	Theme string `json:"theme"`
	Lines []struct {
		Text   string  `json:"text"`
		X      float64 `json:"x"`
		Y      float64 `json:"y"`
		Region string  `json:"region"`
	} `json:"lines"`
}

// OCRImageBytes runs the warm persistent WinRT OCR worker on JPEG/PNG image bytes, returning
// theme ("dark"/"light") and spatially tagged text lines mapped to physical screen coordinates.
func OCRImageBytes(ctx context.Context, imgBytes []byte, originX, originY int, scaleX, scaleY float64) (OCRResult, error) {
	if len(imgBytes) == 0 {
		return OCRResult{}, fmt.Errorf("empty image bytes")
	}
	if scaleX <= 0 {
		scaleX = 1.0
	}
	if scaleY <= 0 {
		scaleY = 1.0
	}
	tmpPath := filepath.Join(os.TempDir(), fmt.Sprintf("gemini_ocr_%d.jpg", time.Now().UnixNano()))
	if err := os.WriteFile(tmpPath, imgBytes, 0600); err != nil {
		return OCRResult{}, err
	}
	defer os.Remove(tmpPath)

	globalOCR.mu.Lock()
	defer globalOCR.mu.Unlock()

	if err := globalOCR.ensureLocked(); err != nil {
		return OCRResult{}, err
	}
	if _, err := io.WriteString(globalOCR.stdin, tmpPath+"\n"); err != nil {
		globalOCR.closeLocked()
		return OCRResult{}, err
	}

	type readRes struct {
		line string
		err  error
	}
	ch := make(chan readRes, 1)
	go func() {
		l, rerr := globalOCR.stdout.ReadString('\n')
		ch <- readRes{line: l, err: rerr}
	}()

	var rawLine string
	select {
	case rr := <-ch:
		if rr.err != nil {
			globalOCR.closeLocked()
			return OCRResult{}, rr.err
		}
		rawLine = strings.TrimSpace(rr.line)
	case <-ctx.Done():
		globalOCR.closeLocked()
		return OCRResult{}, ctx.Err()
	case <-time.After(8 * time.Second):
		globalOCR.closeLocked()
		return OCRResult{}, fmt.Errorf("ocr worker timed out")
	}

	var parsed rawOCRPayload
	if err := json.Unmarshal([]byte(rawLine), &parsed); err != nil {
		return OCRResult{Theme: "unknown"}, nil
	}

	out := OCRResult{Theme: parsed.Theme}
	for _, it := range parsed.Lines {
		t := strings.TrimSpace(it.Text)
		if t == "" {
			continue
		}
		out.Lines = append(out.Lines, OCRLine{
			Text:   t,
			X:      originX + int(it.X*scaleX),
			Y:      originY + int(it.Y*scaleY),
			Region: it.Region,
		})
	}
	return out, nil
}