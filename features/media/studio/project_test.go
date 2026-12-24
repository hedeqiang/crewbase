package studio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProject(t *testing.T) {
	dir := t.TempDir()
	read := func(s string, assets ...string) (Project, error) {
		if err := os.WriteFile(filepath.Join(dir, "film.json"), []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		return Load(dir, "film.json", assets)
	}
	const film = `{"title":"Demo","aspect":"9:16","scenes":[{"seconds":1.2,"source":"demo.mp4","crop":[0,0,640,480],"markers":[{"x":0.1,"y":0.9,"at":0.9}]},{"seconds":2,"title":"Next","bars":[{"label":"Builds","value":4}]}]}`
	p, err := read(film, "demo.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if w, h := p.Size(); w != 720 || h != 1280 || p.Frames() != 80 {
		t.Fatalf("%dx%d %d", w, h, p.Frames())
	}
	if _, err = read(film); err == nil {
		t.Fatal("undeclared source allowed")
	}
	for _, scene := range []string{
		`{"seconds":1,"source":"../file"}`,
		`{"seconds":1,"title":"xs","script":"alert(1)"}`,
		`{"seconds":1,"source":"demo.mp4","crop":[0,0,0,60]}`,
		`{"seconds":1,"source":"demo.mp4","markers":[{"x":3,"y":0}]}`,
		`{"seconds":61,"text":"long"}`,
		`{"seconds":1,"bars":[{"label":"wrong","value":-2}]}`,
		`{"seconds":1,"layout":"canvas","layers":[{"type":"html","color":"#ffffff","w":1,"h":1}]}`,
	} {
		if _, err = read(`{"title":"bad","scenes":[`+scene+`]}`, "../file", "demo.mp4"); err == nil {
			t.Errorf("accepted %s", scene)
		}
	}
}

func TestAssetScope(t *testing.T) {
	ws := t.TempDir()
	outer := filepath.Join(t.TempDir(), "outside.jpg")
	if err := os.WriteFile(outer, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outer, filepath.Join(ws, "link.jpg")); err != nil {
		t.Skip(err)
	}
	if _, err := open(ws, "link.jpg", 100); err == nil {
		t.Fatal("read outside workspace")
	}
	if err := os.WriteFile(filepath.Join(ws, "clip.mp4"), []byte("#EXTM3U\nhttps://example.invalid/video"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := copySource(ws, "clip.mp4", filepath.Join(t.TempDir(), "out"), 100); err == nil {
		t.Fatal("playlist accepted as a video")
	}
}
