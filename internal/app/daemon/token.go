package daemon

import (
	"errors"
	"fmt"
	"os"

	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/health"
)

func takeToken(name string) (string, error) {
	token := os.Getenv(name)
	if token == "" {
		return "", fmt.Errorf("環境変数 %s に Discord の bot トークンを入れてください", name)
	}
	if err := os.Unsetenv(name); err != nil {
		return "", fmt.Errorf("unset %s: %w", name, err)
	}
	return token, nil
}

func takeServiceToken() (health.ServiceToken, error) {
	token := health.ServiceToken{ID: os.Getenv(config.WatchClientIDEnv), Secret: os.Getenv(config.WatchClientSecretEnv)}
	if err := errors.Join(os.Unsetenv(config.WatchClientIDEnv), os.Unsetenv(config.WatchClientSecretEnv)); err != nil {
		return health.ServiceToken{}, fmt.Errorf("unset the service token: %w", err)
	}
	return token, nil
}
