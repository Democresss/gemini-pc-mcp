//go:build !windows

package platform

import (
	"context"
	"errors"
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

// OCRImageBytes is only implemented on Windows via WinRT OCR.
func OCRImageBytes(_ context.Context, _ []byte, _, _ int, _, _ float64) (OCRResult, error) {
	return OCRResult{}, errors.New("WinRT OCR is only supported on Windows")
}
