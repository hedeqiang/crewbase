package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo"
)

func TestStudioDefaultPlacement(t *testing.T) {
	area := mygo.Rectangle{X: -1440, Y: 25, Width: 1440, Height: 800}
	if got := fitStudio(mygo.Rectangle{}, area); got != (mygo.Rectangle{X: -1290, Y: 45, Width: 1140, Height: 760}) {
		t.Fatalf("studio not centered: %+v", got)
	}
}

func TestStudioClampsRestoredBounds(t *testing.T) {
	area := mygo.Rectangle{Y: 24, Width: 1024, Height: 720}
	for _, tc := range []struct {
		saved, want mygo.Rectangle
	}{
		{mygo.Rectangle{X: -1220, Y: -550, Width: 400, Height: 290}, mygo.Rectangle{Y: 24, Width: 790, Height: 550}},
		{mygo.Rectangle{X: 2200, Y: 900, Width: 3, Height: 1}, mygo.Rectangle{X: 234, Y: 194, Width: 790, Height: 550}},
		{mygo.Rectangle{Width: 1300, Height: 900}, area},
		{mygo.Rectangle{X: 50, Y: 100, Width: 832, Height: 589}, mygo.Rectangle{X: 50, Y: 100, Width: 832, Height: 589}},
	} {
		if got := fitStudio(tc.saved, area); got != tc.want {
			t.Errorf("got %+v, want %+v", got, tc.want)
		}
	}
}

func TestStudioPreloadIsScoped(t *testing.T) {
	script := studioPreload("http://127.0.0.1:7788")
	for _, required := range []string{"window.top !== window", `location.origin !== "http://127.0.0.1:7788"`, "Desktop.StudioCommand", studioSceneEvent.Name(), studioStateEvent.Name()} {
		if !strings.Contains(script, required) {
			t.Errorf("missing %q", required)
		}
	}
	if strings.Contains(script, "crewbaseDesktop") || strings.Contains(script, "token") {
		t.Fatal("studio should not bootstrap the workbench")
	}
}
