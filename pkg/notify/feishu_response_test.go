package notify

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type rejectingSender struct {
	err   error
	calls int
}

func (s *rejectingSender) Send(context.Context, Message) error {
	s.calls++
	return s.err
}

func feishuResponseTransport(statusCode int, body string) http.RoundTripper {
	return roundTripFunc(func(request *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: statusCode,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	})
}

func TestParseFeishuResponseRequiresZeroCode(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		wantCode  int
		permanent bool
		wantText  string
	}{
		{name: "minimal success", status: 200, body: `{"code":0}`},
		{name: "documented success", status: 200, body: `{"StatusCode":0,"StatusMessage":"success","code":0,"data":{},"msg":"success"}`},
		{name: "keyword mismatch", status: 200, body: `{"code":19024,"msg":"Key Words Not Found"}`, wantCode: 19024, permanent: true},
		{name: "address allowlist", status: 200, body: `{"code":19022,"msg":"Ip Not Allowed"}`, wantCode: 19022, permanent: true},
		{name: "signature mismatch", status: 200, body: `{"code":19021,"msg":"sign match fail or timestamp is not within one hour from current time"}`, wantCode: 19021, permanent: true},
		{name: "bad request", status: 200, body: `{"code":9499,"msg":"Bad Request"}`, wantCode: 9499, permanent: true},
		{name: "rate limit stays retryable", status: 200, body: `{"code":11232,"msg":"too many request"}`, wantCode: 11232},
		{name: "unknown code stays retryable", status: 200, body: `{"code":19001,"msg":"param invalid"}`, wantCode: 19001},
		{name: "legacy status code nonzero", status: 200, body: `{"StatusCode":19024,"code":0}`, wantCode: 19024},
		{name: "non-json success body", status: 200, body: "webhook secret-token echoed", wantText: "unexpected response"},
		{name: "empty success body", status: 200, body: "", wantText: "unexpected response"},
		{name: "missing code", status: 200, body: `{"msg":"success"}`, wantText: "unexpected response"},
		{name: "array body", status: 200, body: `[{"code":0}]`, wantText: "unexpected response"},
		{name: "http error", status: 500, body: "webhook secret-token echoed", wantText: "HTTP 500"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := parseFeishuResponse(testCase.status, []byte(testCase.body))
			if testCase.wantCode == 0 && testCase.wantText == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("rejection was reported as delivered")
			}
			var reject *FeishuRejectError
			if testCase.wantCode != 0 {
				if !errors.As(err, &reject) || reject.Code != testCase.wantCode || reject.Permanent != testCase.permanent {
					t.Fatalf("error = %#v, want code %d permanent=%v", err, testCase.wantCode, testCase.permanent)
				}
				return
			}
			var rejectPointer *FeishuRejectError
			if errors.As(err, &rejectPointer) {
				t.Fatalf("error = %v, want a plain failure", err)
			}
			if !strings.Contains(err.Error(), testCase.wantText) {
				t.Fatalf("error = %v, want text %q", err, testCase.wantText)
			}
		})
	}
}

func TestFeishuSenderTreatsHTTP200RejectionAsFailure(t *testing.T) {
	sender := testFeishuSender(feishuResponseTransport(http.StatusOK, `{"code":19024,"msg":"Key Words Not Found"}`), FeishuRateLimit{})
	err := sender.Send(context.Background(), Message{Body: `{"msg_type":"interactive"}`})
	var reject *FeishuRejectError
	if !errors.As(err, &reject) || reject.Code != 19024 || !reject.PermanentFailure() {
		t.Fatalf("error = %#v, want permanent code 19024", err)
	}
	if strings.Contains(err.Error(), "Key Words") {
		t.Fatalf("error carried the response body: %v", err)
	}
	success := testFeishuSender(feishuResponseTransport(http.StatusOK, `{"StatusCode":0,"StatusMessage":"success","code":0,"data":{},"msg":"success"}`), FeishuRateLimit{})
	if err := success.Send(context.Background(), Message{Body: `{"msg_type":"interactive"}`}); err != nil {
		t.Fatalf("documented success body rejected: %v", err)
	}
}

func TestOutboxPermanentRejectionFailsOnce(t *testing.T) {
	sender := &rejectingSender{err: &FeishuRejectError{Code: 19024, Permanent: true}}
	outbox, err := NewOutbox("", sender)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1000)
	outbox.SetClock(func() int64 { return now })
	outbox.SetRetryPolicy(5, time.Second, time.Second)
	if _, err := outbox.Enqueue(testMessage("m1")); err != nil {
		t.Fatal(err)
	}
	if delivered, failed := outbox.Flush(context.Background()); delivered != 0 || failed != 1 {
		t.Fatalf("flush delivered=%d failed=%d", delivered, failed)
	}
	messages := outbox.Messages()
	if len(messages) != 1 || messages[0].State != "failed" || messages[0].Attempts != 1 || sender.calls != 1 {
		t.Fatalf("permanent rejection messages=%+v calls=%d", messages, sender.calls)
	}
	now += 10_000
	if delivered, failed := outbox.Flush(context.Background()); delivered != 0 || failed != 0 || sender.calls != 1 {
		t.Fatalf("terminal message was retried delivered=%d failed=%d calls=%d", delivered, failed, sender.calls)
	}
}

func TestOutboxRetryableRejectionKeepsBackoff(t *testing.T) {
	sender := &rejectingSender{err: &FeishuRejectError{Code: 11232}}
	outbox, err := NewOutbox("", sender)
	if err != nil {
		t.Fatal(err)
	}
	now := int64(1000)
	outbox.SetClock(func() int64 { return now })
	outbox.SetRetryPolicy(3, time.Second, time.Second)
	if _, err := outbox.Enqueue(testMessage("m1")); err != nil {
		t.Fatal(err)
	}
	if delivered, failed := outbox.Flush(context.Background()); delivered != 0 || failed != 1 {
		t.Fatalf("flush delivered=%d failed=%d", delivered, failed)
	}
	messages := outbox.Messages()
	if len(messages) != 1 || messages[0].State != "queued" || messages[0].Attempts != 1 || messages[0].NextAttemptMilli != 2000 {
		t.Fatalf("retryable rejection messages=%+v", messages)
	}
	now = 2000
	if delivered, failed := outbox.Flush(context.Background()); delivered != 0 || failed != 1 {
		t.Fatalf("second flush delivered=%d failed=%d", delivered, failed)
	}
	now = 3000
	if delivered, failed := outbox.Flush(context.Background()); delivered != 0 || failed != 1 {
		t.Fatalf("third flush delivered=%d failed=%d", delivered, failed)
	}
	if messages = outbox.Messages(); messages[0].State != "failed" || messages[0].Attempts != 3 {
		t.Fatalf("exhausted rejection messages=%+v", messages)
	}
}
