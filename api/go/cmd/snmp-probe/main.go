// Command snmp-probe performs one site-scoped poll without a Python runtime.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, out io.Writer) int {
	f := flag.NewFlagSet("snmp-probe", flag.ContinueOnError)
	f.SetOutput(out)
	base := f.String("url", "", "HTTPS API origin (no path)")
	agent := f.String("agent-id", "", "probe agent identity")
	keyFile := f.String("api-key-file", "", "file holding the dedicated site probe key; otherwise QDT_SNMP_API_KEY")
	timeout := f.Float64("timeout", 2, "SNMP timeout in seconds (0.1–10)")
	retries := f.Int("retries", 1, "SNMP retries (0–2)")
	dump := f.String("dump", "", "inspect one SNMP device without the API")
	scan := f.String("scan", "", "discover an IPv4 subnet (at most /22) without the API")
	community := f.String("community", "", "diagnostic community; otherwise QDT_SNMP_COMMUNITY or public")
	port := f.Int("port", 161, "SNMP diagnostic port")
	capabilities := f.Bool("capabilities", false, "print the native agent protocol capabilities without network access")
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *capabilities {
		if f.NFlag() != 1 || f.NArg() != 0 {
			fmt.Fprintln(out, "Use --capabilities without other options.")
			return 2
		}
		if _, err := fmt.Fprintln(out, `{"protocol":1,"snmp_dump":true,"snmp_scan":true}`); err != nil {
			return 1
		}
		return 0
	}
	if *dump != "" || *scan != "" {
		if (*dump != "" && *scan != "") || *base != "" || *agent != "" || *keyFile != "" || *port < 1 || *port > 65535 {
			fmt.Fprintln(out, "Choose either --dump or --scan without API options; port must be 1–65535.")
			return 2
		}
		if *community == "" {
			*community = os.Getenv("QDT_SNMP_COMMUNITY")
		}
		if *community == "" {
			*community = "public"
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return runDiagnostic(ctx, *dump, *scan, *community, uint16(*port), time.Duration(*timeout*float64(time.Second)), *retries, out)
	}
	if f.NArg() != 0 || math.IsNaN(*timeout) || *timeout < 0.1 || *timeout > 10 || *retries < 0 || *retries > 2 {
		fmt.Fprintln(out, "Invalid polling options.")
		return 2
	}
	endpoint, err := probeEndpoint(*base, *agent)
	if err != nil {
		fmt.Fprintln(out, err)
		return 2
	}
	key := os.Getenv("QDT_SNMP_API_KEY")
	if *keyFile != "" {
		file, err := os.Open(*keyFile)
		if err != nil {
			fmt.Fprintln(out, "Cannot open API key file.")
			return 2
		}
		info, err := file.Stat()
		if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
			file.Close()
			fmt.Fprintln(out, "API key file must be regular and owner-only (0600 on Unix).")
			return 2
		}
		data, err := io.ReadAll(io.LimitReader(file, 4097))
		file.Close()
		if err != nil || len(data) > 4096 {
			fmt.Fprintln(out, "Cannot read API key file.")
			return 2
		}
		key = strings.TrimSpace(string(data))
	}
	if key == "" || len(key) > 4096 || strings.ContainsAny(key, "\r\n\x00") {
		fmt.Fprintln(out, "Provide a dedicated site key through --api-key-file or QDT_SNMP_API_KEY.")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	err = pollSite(ctx, client, endpoint, key, func(ctx context.Context, d device) reading {
		return pollNetwork(ctx, d, time.Duration(*timeout*float64(time.Second)), *retries)
	}, out)
	if err != nil {
		fmt.Fprintln(out, err)
		return 1
	}
	return 0
}

var agentIdentity = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)

func probeEndpoint(base, agent string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || !agentIdentity.MatchString(agent) {
		return "", errors.New("Use an HTTPS API origin and a valid agent identity")
	}
	u.Path = "/qdt_snmp/probe/" + agent + "/devices/"
	return u.String(), nil
}

func apiRequest(ctx context.Context, client *http.Client, endpoint, key string, payload []reading) ([]byte, error) {
	method := http.MethodGet
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, errors.New("Cannot encode readings")
		}
		method = http.MethodPost
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, errors.New("Invalid API request")
	}
	req.Header.Set("X-API-KEY", key)
	req.Header.Set("Content-Type", "application/json")
	response, err := client.Do(req)
	if err != nil {
		return nil, errors.New("API connection failed; delivery was not retried")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("API returned HTTP %d; delivery was not retried", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 16*1024*1024+1))
	if err != nil || len(data) > 16*1024*1024 {
		return nil, errors.New("Invalid or oversized API response")
	}
	return data, nil
}

func pollSite(ctx context.Context, client *http.Client, endpoint, key string, poll func(context.Context, device) reading, out io.Writer) error {
	data, err := apiRequest(ctx, client, endpoint, key, nil)
	if err != nil {
		return err
	}
	var devices []device
	if json.Unmarshal(data, &devices) != nil || !bytes.HasPrefix(bytes.TrimSpace(data), []byte("[")) {
		return errors.New("Invalid device list")
	}
	if err := validateDevices(devices); err != nil {
		return err
	}
	if len(devices) == 0 {
		_, err := fmt.Fprintln(out, "No SNMP devices configured for this probe.")
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan device, len(devices))
	for _, d := range devices {
		jobs <- d
	}
	close(jobs)
	results := make(chan reading, 8)
	var workers sync.WaitGroup
	for range min(8, len(devices)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for d := range jobs {
				if ctx.Err() != nil {
					return
				}
				result := poll(ctx, d)
				select {
				case results <- result:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	go func() { workers.Wait(); close(results) }()
	defer workers.Wait()
	// Cancel before waiting when a POST fails, so no worker can block on results.
	defer cancel()
	batch := make([]reading, 0, 25)
	failed, total := 0, 0
	post := func() error {
		if len(batch) == 0 {
			return nil
		}
		response, err := apiRequest(ctx, client, endpoint, key, batch)
		if err != nil {
			return err
		}
		var acknowledgement struct {
			Devices *int `json:"devices"`
		}
		if json.Unmarshal(response, &acknowledgement) != nil || acknowledgement.Devices == nil || *acknowledgement.Devices != len(batch) {
			return errors.New("API did not confirm the submitted device count; delivery was not retried")
		}
		total += len(batch)
		batch = batch[:0]
		_, err = fmt.Fprintf(out, "Posted %d readings.\n", total)
		return err
	}
	for result := range results {
		if !result.Reachable {
			failed++
		}
		batch = append(batch, result)
		if len(batch) == 25 {
			if err := post(); err != nil {
				return err
			}
		}
	}
	if ctx.Err() != nil {
		return errors.New("Polling cancelled or deadline exceeded")
	}
	if err := post(); err != nil {
		return err
	}
	if failed > 0 {
		return fmt.Errorf("%d devices returned no usable reading", failed)
	}
	return nil
}
