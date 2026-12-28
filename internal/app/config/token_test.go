package config

import (
	"os"
	"testing"
)

func TestTakeServiceToken(t *testing.T) {
	t.Setenv(WatchClientIDEnv, "id")
	t.Setenv(WatchClientSecretEnv, "secret")
	id, secret, err := TakeServiceToken()
	if err != nil || id != "id" || secret != "secret" {
		t.Errorf("id=%q secret=%q err=%v", id, secret, err)
	}
	for _, name := range []string{WatchClientIDEnv, WatchClientSecretEnv} {
		if v, set := os.LookupEnv(name); set {
			t.Errorf("%s=%q", name, v)
		}
	}
}
