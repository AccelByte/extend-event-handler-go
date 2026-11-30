// Copyright (c) 2026 AccelByte Inc. All Rights Reserved.
// This is licensed software from AccelByte Inc, for limitations
// and restrictions contact your company contract manager.

package common

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"extend-event-handler/pkg/observability"
	pb "extend-event-handler/pkg/pb/accelbyte-asyncapi/iam/account/v1"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func setup(t *testing.T) (*tracetest.SpanRecorder, *bytes.Buffer) {
	t.Helper()

	recorder := tracetest.NewSpanRecorder()
	previousTP := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))

	var buf bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))

	t.Cleanup(func() {
		otel.SetTracerProvider(previousTP)
		slog.SetDefault(previousLogger)
	})

	return recorder, &buf
}

func logLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()

	var lines []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line is not JSON: %q", raw)
		}
		lines = append(lines, line)
	}

	return lines
}

func event() *pb.UserLoggedIn {
	return &pb.UserLoggedIn{
		Id:        "evt-1",
		Name:      "userLoggedIn",
		Namespace: "mygame",
		UserId:    "user-1",
		ClientId:  "client-should-not-be-logged",
		TraceId:   "ab-trace-1",
	}
}

func TestScope_TagEventRecordsIdentityNotPayload(t *testing.T) {
	recorder, buf := setup(t)

	scope := GetScopeFromContext(context.Background(), "LoginHandler.OnMessage")
	scope.TagEvent(event())
	scope.Log.Info("received an event")
	scope.Finish()

	span := recorder.Ended()[0]
	got := map[string]string{}
	for _, kv := range span.Attributes() {
		got[string(kv.Key)] = kv.Value.AsString()
	}
	want := map[string]string{
		observability.AttrMessagingMessageID: "evt-1",
		observability.AttrEventName:          "userLoggedIn",
		observability.AttrAGSNamespace:       "mygame",
		observability.AttrAGSUserID:          "user-1",
		observability.AttrAGSTraceID:         "ab-trace-1",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("span attribute %s = %q, want %q", k, got[k], v)
		}
	}

	if strings.Contains(buf.String(), "client-should-not-be-logged") {
		t.Errorf("event payload leaked into the log: %s", buf.String())
	}

	line := logLines(t, buf)[0]
	for k, v := range want {
		if line[k] != v {
			t.Errorf("log field %s = %v, want %q", k, line[k], v)
		}
	}
	if span.SpanContext().TraceID().String() == "ab-trace-1" {
		t.Error("AGS trace ID must not replace the OTel trace ID")
	}
}

func TestScope_UsesAppTracer(t *testing.T) {
	recorder, _ := setup(t)

	GetScopeFromContext(context.Background(), "LoginHandler.OnMessage").Finish()
	_, reference := observability.StartSpan(context.Background(), "reference")
	reference.End()

	spans := recorder.Ended()
	if got, want := spans[0].InstrumentationScope().Name, spans[1].InstrumentationScope().Name; got != want {
		t.Errorf("scope span uses tracer %q, want the app's single tracer %q", got, want)
	}
}

func TestScope_RecordErrorLogsOnceThroughScopeLogger(t *testing.T) {
	recorder, buf := setup(t)

	scope := GetScopeFromContext(context.Background(), "LoginHandler.OnMessage")
	scope.TagEvent(event())
	observability.RecordError(scope.Ctx, errors.New("boom"), "failed to grant entitlement")
	scope.Finish()

	if status := recorder.Ended()[0].Status().Code; status != codes.Error {
		t.Errorf("span status = %v, want Error", status)
	}

	lines := logLines(t, buf)
	if len(lines) != 1 || lines[0]["level"] != "ERROR" {
		t.Fatalf("want exactly one ERROR line, got %v", lines)
	}
	if lines[0][observability.AttrMessagingMessageID] != "evt-1" {
		t.Errorf("error line missing the event id: logger did not come from the scope")
	}
}
