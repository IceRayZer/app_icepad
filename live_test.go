package main

import (
	"fmt"
	"os"
	"testing"
	"time"
)

// Opens the real Alt+Tab: run with LIVE=1 only.
func TestLiveSwitcher(t *testing.T) {
	if os.Getenv("LIVE") == "" {
		t.Skip()
	}
	go watchFocus()
	time.Sleep(100 * time.Millisecond)
	o := &winOut{}
	o.Key("Alt", true)
	o.tapKey("Tab")
	var log []string
	for _, d := range []string{"Down", "Down", "Down", "Up", "Up", "Up", "Right", "Right", "Right", "Right", "Right", "Right", "Left", "Left", "Left", "Left", "Left", "Left", "Left", "Down", "Down"} {
		ok := o.Nav(d)
		log = append(log, fmt.Sprintf("%s:%v@%d,%d", d, ok, o.sel.l, o.sel.t))
		time.Sleep(30 * time.Millisecond)
	}
	o.tapKey("Esc")
	o.Key("Alt", false)
	for _, l := range log {
		fmt.Println(l)
	}
}
