package userdict

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "user-jisyo")
	os.WriteFile(path, []byte(";; okuri-nasi entries.\nこうえん /公演/\n"), 0o644)
	d := New(path, "")
	if e, ok := d.Lookup("こうえん"); !ok || e.Candidates[0].Word != "公演" {
		t.Fatalf("%+v", e)
	}
	os.WriteFile(path, []byte("こうえん /講演/公演/\n"), 0o644)
	os.Chtimes(path, time.Now().Add(time.Minute), time.Now().Add(time.Minute))
	d.checked = time.Time{} // as if a second went by
	if e, _ := d.Lookup("こうえん"); e.Candidates[0].Word != "講演" {
		t.Errorf("not read again: %+v", e)
	}
	var none *Dict
	if _, ok := none.Lookup("こうえん"); ok {
		t.Error("nil")
	}
}
