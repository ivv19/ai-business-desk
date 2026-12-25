// Package retrieval ranks caller-approved policy candidates with local Ollama.
// A match is a retrieval suggestion. Callers still verify scope, applicability,
// and answer wording before presenting the policy to a customer.
package retrieval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxCandidates = 16
	maxQuestion   = 800
	maxTitle      = 120
	maxPolicy     = 800
	maxResponse   = 1 << 20
	maxDimensions = 2048

	// Conservative initial gates for bge-m3. Verify score separation on actual
	// policies before using results as inputs to a customer-facing response.
	minimumScore = 0.72
	minimumGap   = 0.08
)

type Candidate struct {
	ID    string
	Title string
	Text  string
}

type Match struct {
	ID    string
	Score float64
}

type Client struct {
	endpoint string
	model    string
	http     *http.Client
}

// New returns a disabled client when both settings are empty. A configured
// endpoint must be a bare HTTP origin on a literal loopback IP or localhost.
func New(baseURL, name string) (*Client, error) {
	baseURL, name = strings.TrimSpace(baseURL), strings.TrimSpace(name)
	if baseURL == "" && name == "" {
		return nil, nil
	}
	if !bgeM3(name) {
		return nil, errors.New("retrieval requires bge-m3 or bge-m3:latest")
	}
	endpoint, err := url.Parse(baseURL)
	if err != nil || endpoint.Scheme != "http" || endpoint.User != nil ||
		(endpoint.Path != "" && endpoint.Path != "/") || endpoint.RawPath != "" ||
		endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
		return nil, errors.New("retrieval requires a local Ollama HTTP origin")
	}
	port := endpoint.Port()
	if port != "" {
		value, err := strconv.ParseUint(port, 10, 16)
		if err != nil || value == 0 {
			return nil, errors.New("invalid local Ollama port")
		}
	}
	if strings.EqualFold(endpoint.Hostname(), "localhost") {
		// Avoid looking up localhost through the machine's resolver.
		endpoint.Host = "127.0.0.1"
		if port != "" {
			endpoint.Host = net.JoinHostPort(endpoint.Host, port)
		}
	}
	address := net.ParseIP(endpoint.Hostname())
	if address == nil || !address.IsLoopback() {
		return nil, errors.New("retrieval endpoint must be loopback")
	}
	endpoint.Path = "/api/embed"
	return &Client{
		endpoint: endpoint.String(), model: name,
		http: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				DialContext:        (&net.Dialer{Timeout: time.Second}).DialContext,
				IdleConnTimeout:    30 * time.Second,
				MaxIdleConns:       2,
				MaxConnsPerHost:    2,
				DisableCompression: true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func bgeM3(name string) bool {
	return name == "bge-m3" || name == "bge-m3:latest"
}

// Match returns false when no result clears the confidence and ambiguity gates.
// It rejects oversized or duplicate inputs instead of silently excluding data.
func (c *Client) Match(ctx context.Context, question string, candidates []Candidate) (Match, bool, error) {
	question = strings.TrimSpace(question)
	if c == nil || question == "" || len(candidates) == 0 {
		return Match{}, false, nil
	}
	if utf8.RuneCountInString(question) > maxQuestion || len(candidates) > MaxCandidates {
		return Match{}, false, errors.New("retrieval input exceeds limits")
	}
	texts := make([]string, 1, len(candidates)+1)
	texts[0] = question
	seen := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		if candidate.ID == "" || len(candidate.ID) > 160 || seen[candidate.ID] ||
			strings.TrimSpace(candidate.Text) == "" || utf8.RuneCountInString(candidate.Title) > maxTitle ||
			utf8.RuneCountInString(candidate.Text) > maxPolicy {
			return Match{}, false, errors.New("invalid retrieval candidate")
		}
		seen[candidate.ID] = true
		texts = append(texts, strings.TrimSpace(candidate.Title+"\n"+candidate.Text))
	}
	vectors, err := c.embed(ctx, texts)
	if err != nil {
		return Match{}, false, err
	}
	best, runnerUp := Match{Score: -2}, -2.0
	for index, candidate := range candidates {
		score := 0.0
		for component, value := range vectors[0] {
			score += value * vectors[index+1][component]
		}
		score = math.Max(-1, math.Min(1, score))
		if score > best.Score {
			best, runnerUp = Match{ID: candidate.ID, Score: score}, best.Score
		} else if score > runnerUp {
			runnerUp = score
		}
	}
	if best.Score < minimumScore || best.Score-runnerUp < minimumGap {
		return Match{}, false, nil
	}
	return best, true, nil
}

func (c *Client) embed(ctx context.Context, texts []string) ([][]float64, error) {
	input := struct {
		Model    string   `json:"model"`
		Input    []string `json:"input"`
		Truncate bool     `json:"truncate"`
	}{Model: c.model, Input: texts, Truncate: false}
	data, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.http.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("local embedding service unavailable")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("local embedding service returned HTTP %d", response.StatusCode)
	}
	var result struct {
		Model      string      `json:"model"`
		Embeddings [][]float64 `json:"embeddings"`
	}
	bounded := &io.LimitedReader{R: response.Body, N: maxResponse + 1}
	decoder := json.NewDecoder(bounded)
	if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF || bounded.N <= 0 ||
		!bgeM3(result.Model) || len(result.Embeddings) != len(texts) {
		return nil, errors.New("invalid response from local embedding service")
	}
	dimensions := len(result.Embeddings[0])
	for _, vector := range result.Embeddings {
		if dimensions < 2 || dimensions > maxDimensions || len(vector) != dimensions || !normalize(vector) {
			return nil, errors.New("invalid vector from local embedding service")
		}
	}
	return result.Embeddings, nil
}

func normalize(vector []float64) bool {
	squaredLength := 0.0
	for _, value := range vector {
		squaredLength += value * value
	}
	if squaredLength <= 0 || math.IsNaN(squaredLength) || math.IsInf(squaredLength, 0) {
		return false
	}
	length := math.Sqrt(squaredLength)
	for index := range vector {
		vector[index] /= length
	}
	return true
}
