// Package platform is the lab's only line to the outside: an HTTP client for
// the platform's /lab endpoints. Every call starts here, in the lab. Nothing
// in the lab accepts a call from the platform.
package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Job is a piece of work handed out by the platform (the LabJob schema of
// api/openapi.yaml). The lab has its own Go module and shares no code with the
// platform: the contract is the only thing the two have in common.
//
// GO (JSON): the text between backquotes is a "struct tag". encoding/json
// reads it to know which JSON field goes into which Go field.
type Job struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	PackageID   string `json:"package_id"`
	StrandCount int    `json:"strand_count"`
	// A discard job: why the platform asks for the sequence to be deleted.
	// GO: a pointer, because the platform sends null for the other kinds.
	Reason    *string   `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
	ClaimedAt time.Time `json:"claimed_at"`
}

// Error is an answer from the platform that says no (a 4xx or 5xx status).
// A platform that cannot be reached at all is an ordinary error instead.
type Error struct {
	Status  int    // the HTTP status, such as 409
	Code    string // the platform's stable error code, such as invalid_status
	Message string // the platform's explanation, for people
}

func (e *Error) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("the platform answered %d", e.Status)
	}
	return fmt.Sprintf("the platform answered %d: %s", e.Status, e.Message)
}

// Client calls the platform's lab endpoints with the lab's token.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// New builds a client for the platform at baseURL, such as http://api:8080.
func New(baseURL, token string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		// Go's default HTTP client waits forever. Two minutes covers the
		// download of a large design and nothing more.
		http: &http.Client{Timeout: 2 * time.Minute},
	}
}

// Claim asks for the next job. found is false when nothing is waiting, which
// is the usual answer.
func (c *Client) Claim(ctx context.Context) (job Job, found bool, err error) {
	resp, err := c.do(ctx, http.MethodPost, "/lab/jobs/claim", nil)
	if err != nil {
		return Job{}, false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent {
		return Job{}, false, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(&job); err != nil {
		return Job{}, false, fmt.Errorf("read the claimed job: %w", err)
	}
	return job, true, nil
}

// Design opens the design of a claimed write job, as FASTA text. The caller
// reads it as a stream and must Close it.
func (c *Client) Design(ctx context.Context, jobID string) (io.ReadCloser, error) {
	resp, err := c.do(ctx, http.MethodGet, "/lab/jobs/"+jobID+"/design", nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// ReadInfo says how the read of a recovery was made.
type ReadInfo struct {
	ErrorRate float64 // the share of letters damaged, 0.01 for 1%
	Seed      uint32  // the seed of the random generator
}

// SendReads sends what the lab read from the vault, as FASTA text. size is
// the number of bytes reads will give. info is nil for the read-back of a
// write job, and says how the read was made for a recovery.
func (c *Client) SendReads(ctx context.Context, jobID string, reads io.Reader, size int64, info *ReadInfo) error {
	path := "/lab/jobs/" + jobID + "/reads"
	if info != nil {
		// url.Values builds a query string and escapes it properly.
		query := url.Values{}
		query.Set("error_rate", strconv.FormatFloat(info.ErrorRate, 'f', -1, 64))
		query.Set("seed", strconv.FormatUint(uint64(info.Seed), 10))
		path += "?" + query.Encode()
	}
	resp, err := c.send(ctx, http.MethodPut, path, reads, size, "text/plain")
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Complete reports that the job was done.
func (c *Client) Complete(ctx context.Context, jobID string) error {
	resp, err := c.do(ctx, http.MethodPost, "/lab/jobs/"+jobID+"/complete", nil)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// Fail reports that the job was refused or could not be done, with the reason.
func (c *Client) Fail(ctx context.Context, jobID, reason string) error {
	// json.Marshal builds the JSON and escapes whatever the reason contains.
	body, err := json.Marshal(map[string]string{"reason": reason})
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPost, "/lab/jobs/"+jobID+"/fail", body)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// do sends one request with the lab's token. On a 2xx answer it returns the
// response, whose body the caller must close. Any other answer becomes an
// *Error.
func (c *Client) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	if body == nil {
		return c.send(ctx, method, path, nil, 0, "")
	}
	return c.send(ctx, method, path, bytes.NewReader(body), int64(len(body)), "application/json")
}

// send is do for a body that is a stream of a known size, such as a file.
func (c *Client) send(ctx context.Context, method, path string, body io.Reader, size int64, contentType string) (*http.Response, error) {
	// The context travels with the request: cancelling it aborts the call.
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", contentType)
		// Go can only guess the length of a few in-memory readers. For a
		// file we state it, so the request carries a Content-Length and the
		// platform can refuse an oversize body before receiving it.
		req.ContentLength = size
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("call the platform: %w", err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}

	// A refusal. Read the platform's error format, at most 64 KB of it.
	defer resp.Body.Close()
	apiErr := &Error{Status: resp.StatusCode}
	var parsed struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&parsed) == nil {
		apiErr.Code, apiErr.Message = parsed.Error.Code, parsed.Error.Message
	}
	return nil, apiErr
}
