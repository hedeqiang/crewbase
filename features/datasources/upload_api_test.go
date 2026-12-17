package datasources

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"os"
	"testing"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// The settings page sends a dataset as multipart/form-data, field "file".
func TestUploadFileRouteTakesTheWebForm(t *testing.T) {
	const tok = "test-token-datasources-xxxxxxxxxxxxxxxx"
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	var addr string
	gateway.Listening.Listen(h.Root(), func(a string) { addr = a })
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{tools.Plugin, nil},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": tok}},
		{Plugin, map[string]any{"dir": t.TempDir()}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}

	post := func(name string, data []byte) (int, map[string]any) {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		fw, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(data)
		_ = mw.Close()
		req, _ := http.NewRequest("POST", "http://"+addr+"/api/datasources/upload-file", &body)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// a CSV is not JSON, and neither is the form around it
	csv := []byte("\xef\xbb\xbf姓名,部门\n张伟,研发部\n")
	code, out := post("员工.csv", csv)
	if code != http.StatusOK {
		t.Fatalf("upload: HTTP %d %v", code, out)
	}
	path, _ := out["path"].(string)
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, csv) {
		t.Fatalf("saved file %q: %v, %q", path, err, got)
	}
	if out["name"] != "员工.csv" {
		t.Errorf("name %v", out["name"])
	}
	// larger than the default 8 MB body cap: datasets go up to maxUploadBytes
	big := bytes.Repeat([]byte("1234567,abcdefg\n"), 9<<20/16)
	if code, out := post("big.csv", big); code != http.StatusOK {
		t.Fatalf("9 MB upload: HTTP %d %v", code, out)
	}
	if code, out := post("notes.exe", []byte("x")); code != http.StatusBadRequest {
		t.Fatalf("unsupported type: HTTP %d %v", code, out)
	}
}
