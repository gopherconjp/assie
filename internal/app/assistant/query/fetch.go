package query

import (
	"context"
	"io"
	"os"

	"github.com/gopherconjp/assie/internal/pkg/socket"
)

const DefaultFetchLimit = 30

type FetchRequest struct {
	Target string `json:"target"`
	Limit  int    `json:"limit"`
	Turn   string `json:"turn,omitempty"`
}

func Fetch(ctx context.Context, path, target string, limit int, w io.Writer) error {
	return socket.CallText(ctx, path, FetchRequest{Target: target, Limit: limit, Turn: os.Getenv(TurnEnv)}, w)
}
