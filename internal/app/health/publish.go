package health

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

type ServiceToken struct {
	ID     string
	Secret string
}

type Page struct {
	URL string
	ServiceToken
}

var pageClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p Page) Publish(ctx context.Context, r Report) error {
	b, err := json.Marshal(r)
	if err != nil {
		return fmt.Errorf("encode the report: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("prepare the report: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("CF-Access-Client-Id", p.ID)
	req.Header.Set("CF-Access-Client-Secret", p.Secret)
	res, err := pageClient.Do(req)
	if err != nil {
		return fmt.Errorf("send the report: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("the page answered %s", res.Status)
	}
	return nil
}
