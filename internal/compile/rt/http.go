package rt

// This file is only copied into programs that use http_get, so other
// programs never link the HTTP client.

import (
	"io"
	"net/http"
	"time"
)

func init() {
	client := &http.Client{Timeout: 15 * time.Second}
	HTTPGet = func(url string) (string, int, error) {
		resp, err := client.Get(url)
		if err != nil {
			return "", 0, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		return string(b), resp.StatusCode, err
	}
}
