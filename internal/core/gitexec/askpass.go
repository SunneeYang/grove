package gitexec

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	askPassHeaderToken = "X-Grove-AskPass-Token"
	askPassRoute       = "/askpass"
	askPassMaxBody     = 64 << 10
)

type AskPassKind string

const (
	AskPassGeneric       AskPassKind = "generic"
	AskPassHTTPSUser     AskPassKind = "https_user"
	AskPassHTTPSSecret   AskPassKind = "https_secret"
	AskPassSSHPassphrase AskPassKind = "ssh_passphrase"
	AskPassSSHHostKey    AskPassKind = "ssh_host_key"
)

type AskPassRequest struct {
	Prompt   string
	Kind     AskPassKind
	IsSecret bool
}

type AskPassResponse struct {
	Value     string
	Cancelled bool
}

type AskPassHandler func(ctx context.Context, req AskPassRequest) (AskPassResponse, error)

type askPassWireRequest struct {
	Prompt string `json:"prompt"`
}

type askPassWireResponse struct {
	Value     string `json:"value"`
	Cancelled bool   `json:"cancelled"`
}

// ClassifyAskPassPrompt classifies standard Git and OpenSSH askpass prompts and
// reports whether the user's response should be treated as a secret.
func ClassifyAskPassPrompt(prompt string) (AskPassKind, bool) {
	p := strings.ToLower(strings.TrimSpace(prompt))
	switch {
	case strings.Contains(p, "are you sure you want to continue connecting"),
		strings.Contains(p, "the authenticity of host"),
		strings.Contains(p, "host key verification"):
		return AskPassSSHHostKey, false
	case strings.Contains(p, "passphrase"),
		strings.Contains(p, "enter pin for"):
		return AskPassSSHPassphrase, true
	case strings.Contains(p, "password"),
		strings.Contains(p, "token"),
		strings.Contains(p, "passcode"),
		strings.Contains(p, "secret"):
		return AskPassHTTPSSecret, true
	case strings.Contains(p, "username"),
		strings.HasPrefix(p, "user:"),
		strings.HasPrefix(p, "login:"):
		return AskPassHTTPSUser, false
	default:
		// Mask unknown prompts by default so unrecognized credential queries do not echo secrets.
		return AskPassGeneric, true
	}
}

// AskPassServer bridges Git and OpenSSH askpass helper invocations back to the
// running Grove process over loopback HTTP authenticated by a per-session token.
type AskPassServer struct {
	handler  AskPassHandler
	token    string
	addr     string
	listener net.Listener
	server   *http.Server
	cancel   context.CancelFunc
	done     chan struct{}

	exeMu sync.RWMutex
	exe   string

	closeOnce sync.Once
	closeErr  error
}

// NewAskPassServer starts a loopback AskPass IPC server backed by handler.
func NewAskPassServer(handler AskPassHandler) (*AskPassServer, error) {
	if handler == nil {
		return nil, errors.New("askpass handler is nil")
	}
	var rawToken [32]byte
	if _, err := rand.Read(rawToken[:]); err != nil {
		return nil, fmt.Errorf("generate askpass token: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("resolve current executable: %w", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen askpass loopback: %w", err)
	}

	baseCtx, cancel := context.WithCancel(context.Background())
	s := &AskPassServer{
		handler:  handler,
		token:    hex.EncodeToString(rawToken[:]),
		addr:     "http://" + ln.Addr().String(),
		listener: ln,
		cancel:   cancel,
		done:     make(chan struct{}),
		exe:      exe,
	}

	mux := http.NewServeMux()
	mux.HandleFunc(askPassRoute, s.handleAskPass)
	s.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}

	go func() {
		defer close(s.done)
		_ = s.server.Serve(ln)
	}()
	return s, nil
}

// SetExecutable overrides the helper executable path advertised in Env.
func (s *AskPassServer) SetExecutable(path string) {
	if s == nil {
		return
	}
	s.exeMu.Lock()
	s.exe = path
	s.exeMu.Unlock()
}

// Env returns the environment variables that route Git and OpenSSH prompts to s.
func (s *AskPassServer) Env() []string {
	if s == nil {
		return nil
	}
	s.exeMu.RLock()
	exe := s.exe
	s.exeMu.RUnlock()
	return []string{
		"GIT_ASKPASS=" + exe,
		"SSH_ASKPASS=" + exe,
		"SSH_ASKPASS_REQUIRE=force",
		"GROVE_ASKPASS_MODE=1",
		"GROVE_ASKPASS_ADDR=" + s.addr,
		"GROVE_ASKPASS_TOKEN=" + s.token,
		"GIT_TERMINAL_PROMPT=1",
	}
}

// Close shuts down the loopback server and cancels any in-flight prompt handler.
func (s *AskPassServer) Close() error {
	if s == nil {
		return nil
	}
	s.closeOnce.Do(func() {
		s.cancel()
		s.closeErr = s.server.Close()
		<-s.done
	})
	return s.closeErr
}

func (s *AskPassServer) handleAskPass(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	gotToken := r.Header.Get(askPassHeaderToken)
	if subtle.ConstantTimeCompare([]byte(gotToken), []byte(s.token)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var req askPassWireRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, askPassMaxBody))
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	kind, isSecret := ClassifyAskPassPrompt(req.Prompt)
	resp, err := s.handler(r.Context(), AskPassRequest{
		Prompt:   req.Prompt,
		Kind:     kind,
		IsSecret: isSecret,
	})
	if err != nil {
		http.Error(w, "askpass failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(askPassWireResponse{
		Value:     resp.Value,
		Cancelled: resp.Cancelled,
	})
}

// RunAskPassHelper handles self-invoked GIT_ASKPASS / SSH_ASKPASS execution.
// Callers should invoke it early in main() with os.Args[1:], os.Getenv, os.Stdout.
func RunAskPassHelper(args []string, getenv func(string) string, stdout io.Writer) (handled bool, exitCode int) {
	if getenv == nil || getenv("GROVE_ASKPASS_MODE") != "1" {
		return false, 0
	}
	if stdout == nil {
		return true, 1
	}
	addr := strings.TrimSpace(getenv("GROVE_ASKPASS_ADDR"))
	token := getenv("GROVE_ASKPASS_TOKEN")
	if addr == "" || token == "" {
		return true, 1
	}
	u, err := url.Parse(addr)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		return true, 1
	}

	prompt := extractAskPassPrompt(args)
	body, err := json.Marshal(askPassWireRequest{Prompt: prompt})
	if err != nil {
		return true, 1
	}
	endpoint := strings.TrimRight(addr, "/") + askPassRoute
	httpReq, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return true, 1
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(askPassHeaderToken, token)

	// Bypass environment HTTP proxies so loopback IPC always reaches 127.0.0.1 directly.
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}
	httpResp, err := client.Do(httpReq)
	if err != nil {
		return true, 1
	}
	defer httpResp.Body.Close()
	if httpResp.StatusCode != http.StatusOK {
		return true, 1
	}

	var resp askPassWireResponse
	if err := json.NewDecoder(io.LimitReader(httpResp.Body, askPassMaxBody)).Decode(&resp); err != nil {
		return true, 1
	}
	if resp.Cancelled {
		return true, 1
	}
	if _, err := io.WriteString(stdout, resp.Value+"\n"); err != nil {
		return true, 1
	}
	return true, 0
}

func extractAskPassPrompt(args []string) string {
	afterDoubleDash := false
	for _, arg := range args {
		if afterDoubleDash {
			return arg
		}
		if arg == "--" {
			afterDoubleDash = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			continue
		}
		return arg
	}
	return ""
}
