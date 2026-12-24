// Command loadgen sends PagerDuty-compatible trigger events and reports latency.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

func main() {
	endpoint := flag.String("url", "http://localhost:8080/v2/enqueue", "PagerDuty Events API v2 compatible endpoint")
	routingKey := flag.String("key", "", "ingest source routing key")
	total := flag.Int("n", 2000, "number of events to send")
	concurrency := flag.Int("concurrency", 20, "concurrent senders")
	sameDedupe := flag.Bool("same-dedupe", false, "reuse one dedup_key to measure dedupe-heavy traffic")
	prefix := flag.String("prefix", "load", "dedup_key prefix; change it between runs on the same service")
	timeout := flag.Duration("timeout", 30*time.Second, "per-request timeout")
	flag.Parse()
	if *routingKey == "" {
		fmt.Fprintln(os.Stderr, "-key is required")
		os.Exit(2)
	}
	if *total < 1 || *concurrency < 1 {
		fmt.Fprintln(os.Stderr, "-n and -concurrency must be positive")
		os.Exit(2)
	}
	client := &http.Client{Transport: &http.Transport{MaxIdleConns: 256, MaxIdleConnsPerHost: 256}, Timeout: *timeout}
	latencies := make([]time.Duration, 0, *total)
	var mu sync.Mutex
	var wg sync.WaitGroup
	var errCount atomic.Int64
	jobs := make(chan int)
	start := time.Now()
	for w := 0; w < *concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				dedupe := fmt.Sprintf("%s-%d", *prefix, i)
				if *sameDedupe {
					dedupe = *prefix + "-shared"
				}
				body, _ := json.Marshal(map[string]any{
					"routing_key": *routingKey, "event_action": "trigger", "dedup_key": dedupe,
					"payload": map[string]any{
						"summary": fmt.Sprintf("Load test alert %d", i), "source": "h6n-loadgen", "severity": "warning",
					},
				})
				t0 := time.Now()
				req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, *endpoint, bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				resp, err := client.Do(req)
				d := time.Since(t0)
				if err != nil {
					errCount.Add(1)
				} else {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
					if resp.StatusCode < 200 || resp.StatusCode >= 300 {
						errCount.Add(1)
					}
				}
				mu.Lock()
				latencies = append(latencies, d)
				mu.Unlock()
			}
		}()
	}
	for i := 0; i < *total; i++ {
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	elapsed := time.Since(start)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	pct := func(p float64) time.Duration {
		if len(latencies) == 0 {
			return 0
		}
		idx := int(float64(len(latencies)-1) * p)
		return latencies[idx]
	}
	result := map[string]any{
		"events": *total, "concurrency": *concurrency, "errors": errCount.Load(),
		"elapsed_seconds": elapsed.Seconds(), "rps": float64(*total) / elapsed.Seconds(),
		"p50_ms": float64(pct(0.50).Microseconds()) / 1000.0,
		"p95_ms": float64(pct(0.95).Microseconds()) / 1000.0,
		"p99_ms": float64(pct(0.99).Microseconds()) / 1000.0,
		"max_ms": float64(latencies[len(latencies)-1].Microseconds()) / 1000.0,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(result)
	if errCount.Load() > 0 {
		os.Exit(1)
	}
}
