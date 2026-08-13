package githubconfig

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Store struct {
	Repository string
	Branch     string
	Path       string
	Token      string
	client     *http.Client
}

func New(repository, branch, path, token string) *Store {
	return &Store{
		Repository: repository,
		Branch:     branch,
		Path:       path,
		Token:      token,
		client:     &http.Client{Timeout: 20 * time.Second},
	}
}

func (s *Store) Enabled() bool {
	return s != nil && s.Repository != "" && s.Token != ""
}

type contentResponse struct {
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
	SHA      string `json:"sha"`
}

func (s *Store) Load(ctx context.Context) ([]byte, string, error) {
	if !s.Enabled() {
		return nil, "", fmt.Errorf("GitHub config store is not configured")
	}
	u := fmt.Sprintf("https://api.github.com/repos/%s/contents/%s", s.Repository, strings.TrimPrefix(s.Path, "/"))
	if s.Branch != "" {
		u += "?ref=" + url.QueryEscape(s.Branch)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", err
	}
	s.addHeaders(req)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("GitHub GET config: status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out contentResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, "", err
	}
	if out.Encoding != "base64" {
		return nil, "", fmt.Errorf("unexpected GitHub content encoding %q", out.Encoding)
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
	if err != nil {
		return nil, "", err
	}
	return decoded, out.SHA, nil
}

func (s *Store) Save(ctx context.Context, content []byte, message string) error {
	_, sha, err := s.Load(ctx)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"message": message,
		"content": base64.StdEncoding.EncodeToString(content),
		"sha":     sha,
	}
	if s.Branch != "" {
		payload["branch"] = s.Branch
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	u := fmt.Sprintf("https://api.github.com/repos/%s/contents/%s", s.Repository, strings.TrimPrefix(s.Path, "/"))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	s.addHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return fmt.Errorf("GitHub PUT config: status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func (s *Store) addHeaders(req *http.Request) {
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "FeverBridge")
}
