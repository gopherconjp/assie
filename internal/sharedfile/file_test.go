package sharedfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEditReplacesOnlyTheVersionThatWasRead(t *testing.T) {
	f := File{Path: filepath.Join(t.TempDir(), "routines.yaml")}
	to := func(s string) func([]byte) ([]byte, error) {
		return func([]byte) ([]byte, error) { return []byte(s), nil }
	}
	first, err := f.Edit(Version(nil), to("一"))
	if err != nil || string(first) != "一" {
		t.Fatalf("first=%q err=%v", first, err)
	}
	if _, err := f.Edit(Version(nil), to("二")); err == nil {
		t.Error("an old version must be refused")
	}
	refused := errors.New("だめ")
	if _, err := f.Edit(Version(first), func([]byte) ([]byte, error) { return nil, refused }); !errors.Is(err, refused) {
		t.Errorf("err=%v", err)
	}
	if got, err := f.Current(); err != nil || string(got) != "一" {
		t.Errorf("current=%q err=%v", got, err)
	}
	if info, err := os.Stat(f.Path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", info, err)
	}
}
