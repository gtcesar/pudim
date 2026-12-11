//go:build novte || windows

// Package vte is a small binding to VTE, GNOME's terminal emulator
// widget. This file is the build without it: the "novte" tag, or Windows,
// where VTE does not exist. The Terminal tab then uses the plain command
// console.
package vte

import (
	"errors"

	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// Available reports that this build has VTE.
const Available = false

// Terminal mirrors the real type so callers compile; New never returns one.
type Terminal struct {
	Widget  gtk.Widgetter
	OnSpawn func(err error)
	OnExit  func(status int)
}

// New always fails in this build.
func New(string, int) (*Terminal, error) {
	return nil, errors.New("vte: not built in")
}

func (*Terminal) Spawn(string, []string, []string) {}
func (*Terminal) Running() bool                    { return false }
func (*Terminal) Send(string)                      {}
func (*Terminal) Print(string)                     {}
func (*Terminal) Text() string                     { return "" }
func (*Terminal) HasSelection() bool               { return false }
func (*Terminal) Copy()                            {}
func (*Terminal) Paste()                           {}
func (*Terminal) Reset()                           {}
func (*Terminal) SetColours([]string)              {}
func (*Terminal) Kill()                            {}
