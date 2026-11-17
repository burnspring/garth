// Package bedrock is the model gateway: the only path from a session pod to
// Amazon Bedrock, and the place every model call is metered.
//
// The pod presents its session token as a Bearer token (Pi's
// AWS_BEARER_TOKEN_BEDROCK, pointed here by baseUrl). The gateway resolves it
// to a live session, lets the control plane refuse the call (a model not
// offered, a budget spent), re-signs it with the control plane's own AWS
// credentials, streams the answer back, and reports the tokens it used. The
// pod holds nothing that works against AWS.
package bedrock

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
)

// Caller is the session a call came from.
type Caller struct {
	SessionID string
	UserID    int64
	Username  string
	ProjectID string
}

// Usage is what a call consumed, as Bedrock reported it.
type Usage struct {
	Input, Output, CacheRead, CacheWrite int64
}

// Call is one finished call, for metering.
type Call struct {
	Model    string
	Op       string // converse | converse-stream
	Status   int
	Usage    Usage
	Duration time.Duration
	Bytes    int64
	// ReportedCost is what the provider said it charged (OpenRouter does);
	// nil means price the tokens at the model's rates.
	ReportedCost *float64
}

// Refusal is an error Admit returns to turn a call away with a status and a
// message the agent shows the person.
type Refusal struct {
	Status  int
	Message string
}

func (r *Refusal) Error() string { return r.Message }

// Hooks is the control plane's side of the gateway.
type Hooks interface {
	Resolve(ctx context.Context, token string) (Caller, bool)
	// Admit decides whether the call may go ahead; a *Refusal says why not.
	Admit(ctx context.Context, c Caller, model string) error
	// Record is told about every call that reached Bedrock.
	Record(ctx context.Context, c Caller, call Call)
}

// Releaser is a Hooks that holds something for an admitted call (a slot
// against a budget); Release is called once the call is over and recorded.
type Releaser interface {
	Release(c Caller)
}

// Release tells hooks that implement Releaser that an admitted call is over.
func Release(h Hooks, c Caller) {
	if r, ok := h.(Releaser); ok {
		r.Release(c)
	}
}

type Gateway struct {
	creds    aws.CredentialsProvider
	region   string
	hooks    Hooks
	client   *http.Client
	endpoint string // https://bedrock-runtime.<region>.amazonaws.com unless overridden
}

// Converse and ConverseStream are the only Bedrock operations Pi uses.
var allowedPath = regexp.MustCompile(`^/model/([^/]+)/(converse|converse-stream)$`)

func NewGateway(ctx context.Context, region string, hooks Hooks) (*Gateway, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(region))
	if err != nil {
		return nil, fmt.Errorf("load AWS config: %w", err)
	}
	return New(cfg.Credentials, region, hooks), nil
}

// New builds a gateway on given credentials.
func New(creds aws.CredentialsProvider, region string, hooks Hooks) *Gateway {
	return &Gateway{
		creds: creds, region: region, hooks: hooks,
		client:   &http.Client{},
		endpoint: "https://bedrock-runtime." + region + ".amazonaws.com",
	}
}

// upstreamTimeout bounds one call to Bedrock. The call runs on its own
// context, not the pod's request: a pod that hangs up mid-stream must not
// abort it, or the usage event at its end is never read and the call is
// metered at zero.
const upstreamTimeout = 15 * time.Minute

// SetEndpoint points the gateway at another Bedrock runtime (tests).
func (g *Gateway) SetEndpoint(u string) { g.endpoint = strings.TrimRight(u, "/") }

func bedrockError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	b, _ := json.Marshal(map[string]string{"message": "garth: " + msg})
	_, _ = w.Write(b)
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	caller, ok := g.hooks.Resolve(r.Context(), token)
	if token == "" || !ok {
		bedrockError(w, http.StatusUnauthorized, "unknown or ended session")
		return
	}
	// The SDK escapes the model id in the path (":" -> %3A); match on the
	// decoded form, forward the escaped one unchanged.
	m := allowedPath.FindStringSubmatch(r.URL.Path)
	if r.Method != http.MethodPost || m == nil {
		bedrockError(w, http.StatusForbidden, "only Converse is allowed")
		return
	}
	model, op := m[1], m[2]
	if err := g.hooks.Admit(r.Context(), caller, model); err != nil {
		var ref *Refusal
		if errors.As(err, &ref) {
			bedrockError(w, ref.Status, ref.Message)
		} else {
			bedrockError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	defer Release(g.hooks, caller)
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		bedrockError(w, http.StatusBadRequest, "read body")
		return
	}
	base, err := url.Parse(g.endpoint)
	if err != nil {
		bedrockError(w, http.StatusInternalServerError, err.Error())
		return
	}
	uctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), upstreamTimeout)
	defer cancel()
	out, err := http.NewRequestWithContext(uctx, http.MethodPost, g.endpoint, bytes.NewReader(body))
	if err != nil {
		bedrockError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out.URL = &url.URL{Scheme: base.Scheme, Host: base.Host, Path: r.URL.Path, RawPath: r.URL.RawPath}
	for _, h := range []string{"Content-Type", "Accept", "X-Amzn-Bedrock-Trace", "X-Amzn-Bedrock-Guardrailidentifier", "X-Amzn-Bedrock-Guardrailversion"} {
		if v := r.Header.Get(h); v != "" {
			out.Header.Set(h, v)
		}
	}
	sum := sha256.Sum256(body)
	hash := hex.EncodeToString(sum[:])
	out.Header.Set("X-Amz-Content-Sha256", hash)
	creds, err := g.creds.Retrieve(r.Context())
	if err != nil {
		bedrockError(w, http.StatusBadGateway, "the control plane has no AWS credentials")
		return
	}
	if err := v4.NewSigner().SignHTTP(r.Context(), creds, out, hash, "bedrock", g.region, time.Now()); err != nil {
		bedrockError(w, http.StatusInternalServerError, "sign")
		return
	}
	start := time.Now()
	resp, err := g.client.Do(out)
	if err != nil {
		bedrockError(w, http.StatusBadGateway, err.Error())
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	var meter usageReader
	if op == "converse-stream" && resp.StatusCode == http.StatusOK {
		meter = &streamMeter{}
	} else {
		meter = &jsonMeter{}
	}
	n := stream(w, io.TeeReader(resp.Body, meter))
	call := Call{Model: model, Op: op, Status: resp.StatusCode, Usage: meter.usage(), Duration: time.Since(start), Bytes: n}
	// Metering outlives the pod's request: a dropped connection still used tokens.
	g.hooks.Record(context.WithoutCancel(r.Context()), caller, call)
	slog.Info("bedrock", "session", caller.SessionID, "user", caller.Username, "model", model, "op", op, "status", resp.StatusCode,
		"in", call.Usage.Input, "out", call.Usage.Output, "cache_read", call.Usage.CacheRead, "ms", call.Duration.Milliseconds())
}

// stream copies a response, flushing as it goes so ConverseStream's event
// stream reaches the agent as it is produced.
func stream(w http.ResponseWriter, r io.Reader) int64 {
	f, _ := w.(http.Flusher)
	buf := make([]byte, 16<<10)
	var n int64
	for {
		k, err := r.Read(buf)
		if k > 0 {
			if _, werr := w.Write(buf[:k]); werr != nil {
				// Keep reading so the meter still sees the usage at the end.
				_, _ = io.Copy(io.Discard, r)
				return n
			}
			n += int64(k)
			if f != nil {
				f.Flush()
			}
		}
		if err != nil {
			return n
		}
	}
}

type usageReader interface {
	io.Writer
	usage() Usage
}

// bedrockUsage is the usage object in Converse's answer and in
// ConverseStream's metadata event.
type bedrockUsage struct {
	InputTokens           int64 `json:"inputTokens"`
	OutputTokens          int64 `json:"outputTokens"`
	CacheReadInputTokens  int64 `json:"cacheReadInputTokens"`
	CacheWriteInputTokens int64 `json:"cacheWriteInputTokens"`
}

func (b bedrockUsage) toUsage() Usage {
	return Usage{Input: b.InputTokens, Output: b.OutputTokens, CacheRead: b.CacheReadInputTokens, CacheWrite: b.CacheWriteInputTokens}
}

// jsonMeter buffers a Converse answer (up to 8 MiB) and reads its usage.
type jsonMeter struct{ buf bytes.Buffer }

func (j *jsonMeter) Write(p []byte) (int, error) {
	if j.buf.Len() < 8<<20 {
		j.buf.Write(p)
	}
	return len(p), nil
}

func (j *jsonMeter) usage() Usage {
	var v struct {
		Usage bedrockUsage `json:"usage"`
	}
	_ = json.Unmarshal(j.buf.Bytes(), &v)
	return v.Usage.toUsage()
}
