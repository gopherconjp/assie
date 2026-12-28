package config

import (
	"errors"
	"fmt"
	"os"
)

func TakeDiscordToken(name string) (string, error) {
	token := os.Getenv(name)
	if token == "" {
		return "", fmt.Errorf("環境変数 %s に Discord の bot トークンを入れてください", name)
	}
	if err := os.Unsetenv(name); err != nil {
		return "", fmt.Errorf("unset %s: %w", name, err)
	}
	return token, nil
}

func TakeServiceToken() (id, secret string, err error) {
	id, secret = os.Getenv(WatchClientIDEnv), os.Getenv(WatchClientSecretEnv)
	if err = errors.Join(os.Unsetenv(WatchClientIDEnv), os.Unsetenv(WatchClientSecretEnv)); err != nil {
		return "", "", fmt.Errorf("unset the service token: %w", err)
	}
	return id, secret, nil
}
