package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
)

type diagnosticTransport func(*http.Request) (*http.Response, error)

func (f diagnosticTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestScrobbleAcknowledgementDiagnostics(t *testing.T) {
	for _, tc := range []struct{ name, body, level, reason string }{
		{"verified", `{"episode":{"ids":{"tvdb":123}}}`, "", ""},
		{"missing", `{}`, "WARN", "identity_unverifiable"},
		{"malformed", `{"episode":{"ids":{"tvdb":123}},"private":"secret-title"`, "WARN", "identity_unverifiable"},
		{"trailing", `{"episode":{"ids":{"tvdb":123}}} secret-title`, "WARN", "identity_unverifiable"},
		{"episode conflict", `{"episode":{"ids":{"tvdb":456}},"private":"secret-title"}`, "ERROR", "identity_mismatch"},
		{"series conflict", `{"show":{"ids":{"tvdb":999}},"episode":{"ids":{"tvdb":123}}}`, "ERROR", "identity_mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			posts := 0
			server := NewServer(&http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
				posts++
				return &http.Response{StatusCode: 201, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(tc.body)), Request: r}, nil
			})}, "test").WithLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
			event := reviewScrobbleEvent()
			event.EventId = "secret-event"
			event.PlaybackSessionId = "secret-session"
			event.WatchHistoryId = "secret-history"
			event.Media.Title = "secret-title"
			response := applyEvents(t, server, event)
			if response.GetFault() != nil || len(response.Results) != 1 || response.Results[0].GetFault() != nil || response.Results[0].Status != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || posts != 1 {
				t.Fatalf("response=%v posts=%d", response, posts)
			}
			if tc.level == "" {
				if logs.Len() != 0 {
					t.Fatalf("verified response logged concern: %s", logs.String())
				}
				return
			}
			var record map[string]any
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if record["level"] != tc.level || record["reason"] != tc.reason {
				t.Fatalf("diagnostic=%v", record)
			}
			for key := range record {
				switch key {
				case "time", "level", "msg", "plugin", "operation", "http_status", "reason":
				default:
					t.Fatalf("unexpected field %q", key)
				}
			}
			for _, secret := range []string{"secret-event", "secret-session", "secret-history", "secret-title", testAccessToken} {
				// Event metadata and credentials must not appear in the diagnostic.
				if strings.Contains(record["msg"].(string), secret) || strings.Contains(logs.String(), `"`+secret+`"`) {
					t.Fatalf("private value leaked: %s", logs.String())
				}
			}
		})
	}
}

func TestScrobbleMismatchInvalidatesResolvedCacheAfterAcknowledgement(t *testing.T) {
	var logs bytes.Buffer
	reads, posts := 0, 0
	server := NewServer(&http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"episode":{"ids":{"trakt":999}}}`
		header := make(http.Header)
		if r.Method == http.MethodGet {
			reads++
			body = `[{"type":"episode","episode":{"ids":{"trakt":20,"tvdb":123}}}]`
			header.Set("X-Pagination-Page", "1")
			header.Set("X-Pagination-Page-Count", "1")
			header.Set("X-Pagination-Item-Count", "1")
			header.Set("X-Pagination-Limit", "2")
		} else {
			posts++
		}
		return &http.Response{StatusCode: 200, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}, "test").WithLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	server.writes = newCredentialLimiter(time.Nanosecond, 100)
	server.pages = newCredentialLimiter(time.Nanosecond, 100)
	event := reviewScrobbleEvent()
	event.Media.ExternalIds = map[string]string{"trakt": "20", "tvdb": "123"}
	for range 2 {
		response := applyEvents(t, server, event)
		if got := statuses(t, response, event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED {
			t.Fatalf("status=%v", got)
		}
	}
	if reads != 2 || posts != 2 || strings.Count(logs.String(), `"reason":"identity_mismatch"`) != 2 {
		t.Fatalf("reads=%d posts=%d logs=%s", reads, posts, logs.String())
	}
}

func TestScrobbleTransportDiagnosticAndPredispatchCancellation(t *testing.T) {
	var logs bytes.Buffer
	calls := 0
	server := NewServer(&http.Client{Transport: diagnosticTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("secret-token secret-title secret-url")
	})}, "test").WithLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	client := &apiClient{server: server, token: "secret-token", app: appConfig{clientID: "secret-app", clientSecret: "secret-client-secret"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, fault := client.do(ctx, http.MethodPost, "/scrobble/stop", nil, nil, nil)
	if fault == nil || calls != 0 || logs.Len() != 0 {
		t.Fatalf("pre-dispatch calls=%d fault=%v logs=%s", calls, fault, logs.String())
	}
	// Encoding is another provable pre-dispatch failure.
	_, _, fault = client.do(context.Background(), http.MethodPost, "/scrobble/stop", nil, make(chan int), nil)
	if fault.GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_PERMANENT || calls != 0 || logs.Len() != 0 {
		t.Fatal("encoding failure dispatched or logged uncertain delivery")
	}
	_, _, fault = client.do(context.Background(), http.MethodPost, "/scrobble/stop", nil, nil, nil)
	if fault.GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_TEMPORARY || calls != 1 || !strings.Contains(logs.String(), `"reason":"delivery_unknown"`) {
		t.Fatalf("calls=%d fault=%v logs=%s", calls, fault, logs.String())
	}
	for _, secret := range []string{"secret-token", "secret-title", "secret-url", "secret-app", "secret-client-secret"} {
		if strings.Contains(logs.String(), secret) || strings.Contains(fault.GetSafeMessage(), secret) {
			t.Fatalf("private value leaked: %s", secret)
		}
	}
}

func TestScrobbleMalformedSuccessAcrossLifecycle(t *testing.T) {
	for _, operation := range []pluginv1.WatchSyncOperation{
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_START,
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_PAUSE,
		pluginv1.WatchSyncOperation_WATCH_SYNC_OPERATION_SCROBBLE_STOP,
	} {
		for _, status := range []int{200, 201, 202, 204, 299} {
			t.Run(operation.String()+http.StatusText(status), func(t *testing.T) {
				var logs bytes.Buffer
				server := NewServer(&http.Client{Transport: diagnosticTransport(func(r *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"episode":`)), Request: r}, nil
				})}, "test").WithLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
				event := reviewScrobbleEvent()
				event.Operation = operation
				response := applyEvents(t, server, event)
				if got := statuses(t, response, event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_APPLIED || response.Results[0].Fault != nil || !strings.Contains(logs.String(), `"level":"WARN"`) {
					t.Fatalf("response=%v logs=%s", response, logs.String())
				}
			})
		}
	}
}

func TestScrobbleAmbiguousDeliveryReturnsRetryResult(t *testing.T) {
	var logs bytes.Buffer
	server := NewServer(&http.Client{Transport: scrobbleFailingTransport{}}, "test").WithLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
	event := reviewScrobbleEvent()
	response := applyEvents(t, server, event)
	if got := statuses(t, response, event)[event.EventId]; got != pluginv1.WatchSyncApplyStatus_WATCH_SYNC_APPLY_STATUS_RETRY || response.Results[0].GetFault().GetCode() != pluginv1.WatchSyncFaultCode_WATCH_SYNC_FAULT_CODE_TEMPORARY {
		t.Fatalf("response=%v", response)
	}
}
