//go:build windows

package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// InspectUI inspects the Windows UI Automation accessibility tree for the foreground or target window.
func (b *windowsBackend) InspectUI(ctx context.Context, windowHandle uint64, maxDepth, maxElements int) ([]UIElement, string, error) {
	if maxDepth <= 0 {
		maxDepth = 4
	}
	if maxDepth > 8 {
		maxDepth = 8
	}
	if maxElements <= 0 {
		maxElements = 120
	}
	if maxElements > 300 {
		maxElements = 300
	}

	hwnd := uintptr(windowHandle)
	if hwnd == 0 {
		hwnd, _, _ = procGetForegroundWindow.Call()
	}
	if hwnd == 0 {
		return nil, "", errors.New("no foreground window found")
	}
	winTitle := getWindowTitle(hwnd)

	script := fmt.Sprintf(`
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName UIAutomationClient
Add-Type -AssemblyName UIAutomationTypes
$root = [System.Windows.Automation.AutomationElement]::FromHandle([IntPtr]::new(%d))
if ($null -eq $root) { Write-Output '[]'; exit 0 }
$walker = [System.Windows.Automation.TreeWalker]::ControlViewWalker
$results = New-Object System.Collections.ArrayList
$maxDepth = %d
$maxElems = %d

function Walk($el, $depth) {
  if ($results.Count -ge $maxElems -or $depth -gt $maxDepth) { return }
  try {
    $rect = $el.Current.BoundingRectangle
    $name = $el.Current.Name
    $aid = $el.Current.AutomationId
    $ctype = $el.Current.ControlType.ProgrammaticName -replace '^ControlType\.', ''
    $enabled = $el.Current.IsEnabled
    if (-not [double]::IsInfinity($rect.Width) -and -not [double]::IsInfinity($rect.Height) -and $rect.Width -gt 0 -and $rect.Height -gt 0) {
      if ($name -or $aid -or $ctype -in @('Button','Edit','Text','Hyperlink','MenuItem','TabItem','CheckBox','RadioButton','ComboBox','ListItem','TreeItem')) {
        $x = [int][math]::Round($rect.X)
        $y = [int][math]::Round($rect.Y)
        $w = [int][math]::Round($rect.Width)
        $h = [int][math]::Round($rect.Height)
        [void]$results.Add([pscustomobject]@{
          name = $name
          control_type = $ctype
          automation_id = $aid
          x = $x
          y = $y
          width = $w
          height = $h
          center_x = [int]($x + $w / 2)
          center_y = [int]($y + $h / 2)
          enabled = [bool]$enabled
        })
      }
    }
    $child = $walker.GetFirstChild($el)
    while ($null -ne $child -and $results.Count -lt $maxElems) {
      Walk $child ($depth + 1)
      $child = $walker.GetNextSibling($child)
    }
  } catch {}
}

Walk $root 0
if ($results.Count -eq 0) {
  Write-Output '[]'
} else {
  $results | ConvertTo-Json -Compress -Depth 4
}
`, uint64(hwnd), maxDepth, maxElements)

	execCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(execCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, winTitle, fmt.Errorf("UI automation inspect failed: %w (%s)", err, strings.TrimSpace(stderr.String()))
	}

	raw := strings.TrimSpace(stdout.String())
	if raw == "" || raw == "[]" {
		return []UIElement{}, winTitle, nil
	}
	// PowerShell ConvertTo-Json emits a single object instead of an array when Count == 1.
	if strings.HasPrefix(raw, "{") {
		var single UIElement
		if err := json.Unmarshal([]byte(raw), &single); err != nil {
			return nil, winTitle, fmt.Errorf("parse UIA JSON: %w", err)
		}
		return []UIElement{single}, winTitle, nil
	}
	var elems []UIElement
	if err := json.Unmarshal([]byte(raw), &elems); err != nil {
		return nil, winTitle, fmt.Errorf("parse UIA JSON array: %w", err)
	}
	return elems, winTitle, nil
}

// Notify displays a native Windows toast notification.
func (b *windowsBackend) Notify(ctx context.Context, title, message string) error {
	if strings.TrimSpace(title) == "" {
		title = "PC Control (gemini-pc-mcp)"
	}
	esc := func(s string) string {
		s = strings.ReplaceAll(s, "&", "&amp;")
		s = strings.ReplaceAll(s, "<", "&lt;")
		s = strings.ReplaceAll(s, ">", "&gt;")
		s = strings.ReplaceAll(s, "'", "''")
		return s
	}
	script := fmt.Sprintf(`
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] | Out-Null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] | Out-Null
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$xml.LoadXml("<toast><visual><binding template='ToastText02'><text id='1'>%s</text><text id='2'>%s</text></binding></visual></toast>")
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
$notifier = [Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe')
$notifier.Show($toast)
`, esc(title), esc(message))

	execCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(execCtx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("toast notification failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// MediaControl sends native Windows media transport and volume keys via SendInput.
func (b *windowsBackend) MediaControl(_ context.Context, action string, steps int) error {
	if steps <= 0 {
		steps = 1
	}
	if steps > 50 {
		steps = 50
	}
	var keyName string
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "play_pause", "play", "pause":
		keyName = "media_play_pause"
		steps = 1
	case "next":
		keyName = "media_next"
		steps = 1
	case "prev", "previous":
		keyName = "media_prev"
		steps = 1
	case "stop":
		keyName = "media_stop"
		steps = 1
	case "mute":
		keyName = "volume_mute"
		steps = 1
	case "volume_up":
		keyName = "volume_up"
	case "volume_down":
		keyName = "volume_down"
	default:
		return fmt.Errorf("unsupported media_control action %q (use play_pause, next, prev, stop, mute, volume_up, volume_down)", action)
	}
	vk, ext, err := parseVirtualKey(keyName)
	if err != nil {
		return err
	}
	for i := 0; i < steps; i++ {
		if err := sendKeyTap(vk, ext); err != nil {
			return err
		}
		if steps > 1 {
			time.Sleep(25 * time.Millisecond)
		}
	}
	return nil
}
