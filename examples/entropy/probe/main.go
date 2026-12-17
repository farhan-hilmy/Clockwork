// Command probe is what the Entropy experiments in examples/entropy run
// against Clockwork. Each subcommand does one end-to-end check, prints what
// it saw, and exits 0 only when Clockwork behaved:
//
//	run            create the probe task if needed, run it now, wait for it to succeed
//	webhook-send   create the probe webhook if needed, and queue a test event to it
//	webhook-deliver  the same, then wait until that event is delivered
//	webhook-check  succeed when no delivery to the probe webhook is pending or failed
//	receiver       a webhook receiver that answers 204 (the experiments break it)
//
// It talks to CLOCKWORK_URL, or ENTROPY_BASE_URL when Entropy runs it, with
// CLOCKWORK_ADMIN_TOKEN. Standard library only.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// Both are found by name, so running a probe again reuses them.
const (
	taskName    = "entropy-probe"
	webhookDesc = "entropy-probe"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: probe run | webhook-send | webhook-deliver | webhook-check | receiver")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	var err error
	switch os.Args[1] {
	case "receiver":
		err = receiver()
	case "run":
		err = newClient().run(ctx)
	case "webhook-send":
		err = newClient().webhookSend(ctx)
	case "webhook-deliver":
		err = newClient().webhookDeliver(ctx)
	case "webhook-check":
		err = newClient().webhookCheck(ctx)
	default:
		err = fmt.Errorf("unknown subcommand %q", os.Args[1])
	}
	if err != nil {
		fmt.Println("FAIL:", err)
		os.Exit(1)
	}
}

// receiver accepts every webhook. During an experiment Entropy sits between
// Clockwork and this process, so "the receiver is down" is a fault, not a
// stopped process.
func receiver() error {
	addr := envOr("RECEIVER_ADDR", "127.0.0.1:9100")
	fmt.Println("webhook receiver listening on", addr)
	return http.ListenAndServe(addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.Method != http.MethodPost {
			return // Entropy's reachability checks; answer 200 quietly
		}
		fmt.Printf("%s received %s %s\n", time.Now().Format(time.TimeOnly), r.Header.Get("Clockwork-Event"), r.Header.Get("Clockwork-Delivery"))
		w.WriteHeader(http.StatusNoContent)
	}))
}

// run proves the whole path works: the API writes a run to Postgres, a worker
// claims it, calls Clockwork's own /healthz, and records the result.
func (c client) run(ctx context.Context) error {
	taskID, err := c.ensureTask(ctx)
	if err != nil {
		return fmt.Errorf("task: %w", err)
	}
	var exe struct{ ID string }
	hdr := map[string]string{"Idempotency-Key": "entropy-" + randomHex()}
	if err := c.do(ctx, "POST", "/tasks/"+taskID+"/run", nil, hdr, &exe); err != nil {
		return fmt.Errorf("run now: %w", err)
	}
	start := time.Now()
	for {
		var e struct{ Status string }
		if err := c.do(ctx, "GET", "/executions/"+exe.ID, nil, nil, &e); err != nil {
			return fmt.Errorf("execution %s: %w", exe.ID, err)
		}
		switch e.Status {
		case "succeeded":
			fmt.Printf("run succeeded: %s in %d ms\n", exe.ID, time.Since(start).Milliseconds())
			return nil
		case "queued", "running":
		default:
			return fmt.Errorf("execution %s ended %s", exe.ID, e.Status)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("execution %s still %s: %w", exe.ID, e.Status, ctx.Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (c client) ensureTask(ctx context.Context) (string, error) {
	var page struct{ Tasks []struct{ ID, Name string } }
	if err := c.do(ctx, "GET", "/tasks?q="+url.QueryEscape(taskName), nil, nil, &page); err != nil {
		return "", err
	}
	for _, t := range page.Tasks {
		if t.Name == taskName {
			return t.ID, nil
		}
	}
	var created struct{ ID string }
	err := c.do(ctx, "POST", "/tasks", map[string]any{
		"name":            taskName,
		"description":     "Run on demand by examples/entropy/probe. Calls Clockwork's own /healthz.",
		"runner":          map[string]any{"type": "http", "config": map[string]any{"method": "GET", "url": c.root + "/healthz"}},
		"timeout_seconds": 5,
	}, nil, &created)
	return created.ID, err
}

func (c client) webhookSend(ctx context.Context) error {
	id, err := c.ensureWebhook(ctx)
	if err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	var d struct{ ID string }
	if err := c.do(ctx, "POST", "/webhooks/"+id+"/test", nil, nil, &d); err != nil {
		return fmt.Errorf("send test event: %w", err)
	}
	fmt.Println("test event queued:", d.ID)
	return nil
}

// webhookDeliver sends a test event and waits until it is delivered, so the
// time it takes includes the receiver. Entropy's route check relies on that:
// it times a command with and without latency on the receiver's proxy.
func (c client) webhookDeliver(ctx context.Context) error {
	id, err := c.ensureWebhook(ctx)
	if err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	var d struct{ ID string }
	if err := c.do(ctx, "POST", "/webhooks/"+id+"/test", nil, nil, &d); err != nil {
		return fmt.Errorf("send test event: %w", err)
	}
	start := time.Now()
	for {
		var got delivery
		if err := c.do(ctx, "GET", "/webhooks/"+id+"/deliveries/"+d.ID, nil, nil, &got); err != nil {
			return fmt.Errorf("delivery %s: %w", d.ID, err)
		}
		switch {
		case got.Status == "delivered":
			fmt.Printf("delivered: %s in %d ms\n", d.ID, time.Since(start).Milliseconds())
			// The send alone, from the dispatcher's claim to the receiver's
			// answer, by Clockwork's clock. Entropy's route check reads a line
			// like "(204) - 12 ms" in place of the command's run time, which
			// also counts go run's startup and the dispatcher's 1 s polling.
			if got.LastAttemptAt != nil && got.DeliveredAt != nil && got.LastStatusCode != nil {
				fmt.Printf("send: (%d) - %d ms\n", *got.LastStatusCode, got.DeliveredAt.Sub(*got.LastAttemptAt).Milliseconds())
			}
			return nil
		case got.Status == "failed" || got.attemptFailed():
			return fmt.Errorf("delivery %s: %s after %d attempts", d.ID, got.Status, got.Attempts)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("delivery %s still %s: %w", d.ID, got.Status, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (c client) webhookCheck(ctx context.Context) error {
	id, err := c.ensureWebhook(ctx)
	if err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	var page struct{ Deliveries []delivery }
	if err := c.do(ctx, "GET", "/webhooks/"+id+"/deliveries?limit=200", nil, nil, &page); err != nil {
		return fmt.Errorf("deliveries: %w", err)
	}
	n := map[string]int{}
	for _, d := range page.Deliveries {
		n[d.Status]++
		if d.Status == "pending" && d.attemptFailed() {
			fmt.Printf("still retrying: %s after %d attempts\n", d.ID, d.Attempts)
		}
	}
	fmt.Printf("deliveries: delivered=%d pending=%d failed=%d\n", n["delivered"], n["pending"], n["failed"])
	if n["pending"] > 0 || n["failed"] > 0 {
		return errors.New("not every delivery has been delivered")
	}
	return nil
}

type delivery struct {
	ID, Status     string
	Attempts       int
	LastError      *string    `json:"last_error"`
	LastStatusCode *int       `json:"last_status_code"`
	LastAttemptAt  *time.Time `json:"last_attempt_at"`
	DeliveredAt    *time.Time `json:"delivered_at"`
}

// attemptFailed reports whether an attempt failed. attempts alone doesn't say:
// the dispatcher counts an attempt when it claims the delivery, before sending.
func (d delivery) attemptFailed() bool {
	return d.Status == "pending" && (d.LastError != nil || d.LastStatusCode != nil)
}

func (c client) ensureWebhook(ctx context.Context) (string, error) {
	target := envOr("RECEIVER_URL", "http://127.0.0.1:19100/")
	var list struct {
		Webhooks []struct{ ID, URL, Description string }
	}
	if err := c.do(ctx, "GET", "/webhooks", nil, nil, &list); err != nil {
		return "", err
	}
	for _, w := range list.Webhooks {
		if w.Description == webhookDesc && w.URL == target {
			return w.ID, nil
		}
	}
	var created struct{ ID string }
	err := c.do(ctx, "POST", "/webhooks", map[string]any{
		"url": target, "description": webhookDesc, "events": []string{"webhook.test"},
	}, nil, &created)
	return created.ID, err
}

type client struct {
	root, token string
	http        *http.Client
}

func newClient() client {
	root := envOr("CLOCKWORK_URL", envOr("ENTROPY_BASE_URL", "http://127.0.0.1:18090"))
	token := os.Getenv("CLOCKWORK_ADMIN_TOKEN")
	if token == "" {
		fmt.Println("FAIL: set CLOCKWORK_ADMIN_TOKEN")
		os.Exit(1)
	}
	return client{root: root, token: token, http: &http.Client{Timeout: 10 * time.Second}}
}

func (c client) do(ctx context.Context, method, path string, body any, hdr map[string]string, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.root+"/api/v1"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode >= 400 {
		return fmt.Errorf("%s %s: HTTP %d: %s", method, path, res.StatusCode, bytes.TrimSpace(b))
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func randomHex() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
