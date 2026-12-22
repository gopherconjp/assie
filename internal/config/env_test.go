package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadEnvFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "env")
	body := "# comment\n\nDA_TEST_A=plain\nexport DA_TEST_B=\"quoted value\"\nDA_TEST_C='x=y'\nDA_TEST_SET=fromfile\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"DA_TEST_A", "DA_TEST_B", "DA_TEST_C"} {
		t.Setenv(k, "")
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DA_TEST_SET", "already")
	if err := LoadEnvFile(p); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"DA_TEST_A": "plain", "DA_TEST_B": "quoted value", "DA_TEST_C": "x=y", "DA_TEST_SET": "already"}
	for k, v := range want {
		if got := os.Getenv(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestLoadEnvFileMissing(t *testing.T) {
	if err := LoadEnvFile(filepath.Join(t.TempDir(), "none")); err != nil {
		t.Errorf("missing file: %v", err)
	}
}

func TestLoadEnvFileInvalid(t *testing.T) {
	p := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(p, []byte("NOEQUALS\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadEnvFile(p); err == nil {
		t.Error("want error")
	}
}
