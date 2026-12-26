package infrastructure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/itzLilix/sessionzero-shared/dtos"
)

const (
	profileBatchCap     = 100
	internalTokenHeader = "X-Internal-Token"
)

type HTTPProfileClient struct {
	baseURL string
	client  *http.Client
	internalToken string
}

func NewHTTPProfileClient(baseURL, token string, timeout time.Duration) *HTTPProfileClient {
	return &HTTPProfileClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		client:  &http.Client{Timeout: timeout},
		internalToken: token,
	}
}

func (c *HTTPProfileClient) GetBriefs(ctx context.Context, ids []string) (map[string]dtos.UserBrief, error) {
	if len(ids) == 0 {
		return map[string]dtos.UserBrief{}, nil
	}

	seen := make(map[string]struct{}, len(ids))
	deduped := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		deduped = append(deduped, id)
	}
	if len(deduped) == 0 {
		return map[string]dtos.UserBrief{}, nil
	}

	out := make(map[string]dtos.UserBrief, len(deduped))
	for batch := range slices.Chunk(deduped, profileBatchCap) {
		if err := c.fetchBriefs(ctx, batch, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// GetBriefsByUsernames finds the users with these usernames, in any case.
func (c *HTTPProfileClient) GetBriefsByUsernames(ctx context.Context, usernames []string) (map[string]dtos.UserBrief, error) {
	out := make(map[string]dtos.UserBrief, len(usernames))
	for batch := range slices.Chunk(usernames, profileBatchCap) {
		q := url.Values{}
		q.Set("usernames", strings.Join(batch, ","))
		if err := c.getBriefs(ctx, "/internal/briefs/by-username?"+q.Encode(), out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// fetchBriefs adds the profiles of at most profileBatchCap users to out.
func (c *HTTPProfileClient) fetchBriefs(ctx context.Context, ids []string, out map[string]dtos.UserBrief) error {
	q := url.Values{}
	q.Set("ids", strings.Join(ids, ","))
	return c.getBriefs(ctx, "/internal/briefs?"+q.Encode(), out)
}

func (c *HTTPProfileClient) getBriefs(ctx context.Context, path string, out map[string]dtos.UserBrief) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return fmt.Errorf("build profile request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(internalTokenHeader, c.internalToken)

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("call profile service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("profile service returned %d", resp.StatusCode)
	}

	var briefs []dtos.UserBrief
	if err := json.NewDecoder(resp.Body).Decode(&briefs); err != nil {
		return fmt.Errorf("decode profile response: %w", err)
	}

	for _, b := range briefs {
		if b.ID == "" {
			continue
		}
		out[b.ID] = b
	}
	return nil
}

func (c *HTTPProfileClient) UpdateStats(ctx context.Context, stat map[string]int, statName dtos.UserStatName) error {
	endpoint := c.baseURL + "/internal/stats"

	type request struct {
		Stats map[string]int `json:"stats"`
		StatName string `json:"statName"`
	}
	content := &request{Stats: stat, StatName: string(statName)}
	jsonData, err := json.Marshal(content)
	if err != nil {
        return fmt.Errorf("encode stats body: %w", err)
    }
	
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, endpoint, bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("stats request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(internalTokenHeader, c.internalToken)

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("call profile service: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("profile service returned %d", resp.StatusCode)
	}
	return nil
}