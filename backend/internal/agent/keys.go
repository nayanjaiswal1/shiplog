package agent

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp/kb"
)

// keyByName maps a DOM key name ("Enter", "ArrowDown", "a") to kb's rune.
var keyByName = func() map[string]rune {
	m := map[string]rune{}
	for r, k := range kb.Keys {
		if k.Key == "" {
			continue
		}
		name := strings.ToLower(k.Key)
		if old, ok := m[name]; !ok || r < old {
			m[name] = r
		}
	}
	for alias, name := range map[string]string{
		"return": "enter", "esc": "escape", "del": "delete", "space": " ", "up": "arrowup",
		"down": "arrowdown", "left": "arrowleft", "right": "arrowright", "pgup": "pageup", "pgdn": "pagedown",
	} {
		if r, ok := m[name]; ok {
			m[alias] = r
		}
	}
	return m
}()

// modifier bits of CDP input events.
var modifierBits = map[string]int64{
	"alt": 1, "option": 1, "ctrl": 2, "control": 2, "meta": 4, "cmd": 4, "command": 4, "super": 4, "win": 4, "shift": 8,
}

// parseChord splits "ctrl+shift+a" into the key rune and modifier bits.
func parseChord(chord string) (rune, int64, error) {
	parts := strings.Split(chord, "+")
	var mods int64
	for _, p := range parts[:len(parts)-1] {
		bit, ok := modifierBits[strings.ToLower(p)]
		if !ok {
			return 0, 0, fmt.Errorf("unknown modifier %q", p)
		}
		mods |= bit
	}
	last := parts[len(parts)-1]
	if utf8.RuneCountInString(last) == 1 {
		r, _ := utf8.DecodeRuneInString(last)
		return r, mods, nil
	}
	r, ok := keyByName[strings.ToLower(last)]
	if !ok {
		return 0, 0, fmt.Errorf("unknown key %q", last)
	}
	return r, mods, nil
}

// ParseModifiers turns "shift" or "ctrl+shift" into modifier bits.
func ParseModifiers(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
	var mods int64
	for _, p := range strings.Split(s, "+") {
		bit, ok := modifierBits[strings.ToLower(strings.TrimSpace(p))]
		if !ok {
			return 0, fmt.Errorf("unknown modifier %q", p)
		}
		mods |= bit
	}
	return mods, nil
}

// Press presses a key, a chord ("ctrl+a") or a space-separated sequence
// ("Backspace Backspace"), repeat times.
func (tab *Tab) Press(ctx context.Context, spec string, repeat int) error {
	if repeat < 1 {
		repeat = 1
	}
	chords := strings.Fields(spec)
	if len(chords) == 0 {
		return fmt.Errorf("no key given")
	}
	for range repeat {
		for _, c := range chords {
			r, mods, err := parseChord(c)
			if err != nil {
				return err
			}
			for _, ev := range kb.Encode(r) {
				ev.Modifiers |= mods
				if mods&^8 != 0 && ev.Type == input.DispatchKeyEventTypeChar {
					continue // ctrl/alt/meta chords type no text
				}
				if mods&^8 != 0 {
					ev.Text, ev.UnmodifiedText = "", ""
				}
				if _, err := cdp.Call(ctx, tab.t, input.DispatchKeyEvent, *ev); err != nil {
					return fmt.Errorf("key %s: %w", c, err)
				}
			}
		}
	}
	return nil
}
