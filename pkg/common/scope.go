// Copyright (c) 2023 AccelByte Inc. All Rights Reserved.
// This is licensed software from AccelByte Inc, for limitations
// and restrictions contact your company contract manager.

package common

import (
	"context"
	"fmt"
	"log/slog"

	"extend-event-handler/pkg/observability"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// GetScopeFromContext used to get Scope from the gRPC context
func GetScopeFromContext(ctx context.Context, name string) *Scope {
	return ChildScopeFromRemoteScope(ctx, name)
}

func ChildScopeFromRemoteScope(ctx context.Context, name string) *Scope {
	tracerCtx, span := observability.Tracer().Start(ctx, name)

	return newScope(tracerCtx, span, slog.Default())
}

// Scope used as the envelope to combine and transport request-related information by the chain of function calls.
//
// Spans come from the app's single tracer (observability.Tracer), and Log is bound to the scope's
// span, so every line written through it carries trace_id and span_id even without a context.
// Ctx carries the same logger, so observability.RecordError(scope.Ctx, ...) logs through it too.
type Scope struct {
	Ctx     context.Context
	TraceID string
	span    oteltrace.Span
	Log     *slog.Logger
	baseLog *slog.Logger
}

func newScope(ctx context.Context, span oteltrace.Span, baseLog *slog.Logger) *Scope {
	log := slog.New(spanBoundHandler{Handler: baseLog.Handler(), ctx: ctx})

	return &Scope{
		Ctx:     observability.ContextWithLogger(ctx, log),
		TraceID: span.SpanContext().TraceID().String(),
		span:    span,
		Log:     log,
		baseLog: baseLog,
	}
}

// spanBoundHandler hands the scope's context to the handler when a record is logged without one
// (scope.Log.Info rather than InfoContext), so observability's traceHandler can still add
// trace_id and span_id. A context passed explicitly that carries its own span wins.
type spanBoundHandler struct {
	slog.Handler
	ctx context.Context
}

func (h spanBoundHandler) Handle(ctx context.Context, r slog.Record) error {
	if !oteltrace.SpanContextFromContext(ctx).IsValid() {
		ctx = h.ctx
	}

	return h.Handler.Handle(ctx, r)
}

func (h spanBoundHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return spanBoundHandler{Handler: h.Handler.WithAttrs(attrs), ctx: h.ctx}
}

func (h spanBoundHandler) WithGroup(name string) slog.Handler {
	return spanBoundHandler{Handler: h.Handler.WithGroup(name), ctx: h.ctx}
}

// Event is the envelope every AGS event message shares; the generated getters satisfy it.
type Event interface {
	GetId() string
	GetName() string
	GetNamespace() string
	GetUserId() string
	GetTraceId() string
}

// TagEvent records the event's identity on the scope span and on every line the scope logs from
// here on. Only identifiers are recorded, never the event payload.
//
// The event's traceId is the AGS trace ID (X-Ab-TraceID). It is kept as ags.trace_id and never
// replaces the OTel trace ID.
func (s *Scope) TagEvent(event Event) {
	attrs := []attribute.KeyValue{
		attribute.String(observability.AttrMessagingMessageID, event.GetId()),
		attribute.String(observability.AttrEventName, event.GetName()),
		attribute.String(observability.AttrAGSNamespace, event.GetNamespace()),
		attribute.String(observability.AttrAGSUserID, event.GetUserId()),
	}
	if traceID := event.GetTraceId(); traceID != "" {
		attrs = append(attrs, attribute.String(observability.AttrAGSTraceID, traceID))
	}
	s.span.SetAttributes(attrs...)

	logArgs := make([]any, 0, len(attrs))
	for _, kv := range attrs {
		logArgs = append(logArgs, slog.String(string(kv.Key), kv.Value.AsString()))
	}
	s.baseLog = s.baseLog.With(logArgs...)
	s.Log = slog.New(spanBoundHandler{Handler: s.baseLog.Handler(), ctx: s.Ctx})
	s.Ctx = observability.ContextWithLogger(s.Ctx, s.Log)
}

// SetLogger allows for setting a different logger than the default std logger. This is mostly useful for testing.
func (s *Scope) SetLogger(logger *slog.Logger) {
	s.baseLog = logger
	s.Log = slog.New(spanBoundHandler{Handler: logger.Handler(), ctx: s.Ctx})
	s.Ctx = observability.ContextWithLogger(s.Ctx, s.Log)
}

// Finish finishes current scope
func (s *Scope) Finish() {
	s.span.End()
}

// TraceEvent creates a human-readable message on the span -- typically representing that "something happened"
func (s *Scope) TraceEvent(eventMessage string) {
	s.span.AddEvent(eventMessage)
}

// TraceTag sends a tag into tracer
func (s *Scope) TraceTag(key, value string) {
	s.AddBaggage(key, value)
}

// AddBaggage adds metadata to the span. Use SetAttributes for other value objects besides a String
func (s *Scope) AddBaggage(key string, value string) {
	s.span.SetAttributes(attribute.String(key, value))
}

// SetAttributes adds attributes onto a span based on the value object type
func (s *Scope) SetAttributes(key string, value any) {
	switch v := value.(type) {
	case bool:
		s.span.SetAttributes(attribute.Bool(key, v))
	case string:
		s.span.SetAttributes(attribute.String(key, v))
	case int:
		s.span.SetAttributes(attribute.Int(key, v))
	case int64:
		s.span.SetAttributes(attribute.Int64(key, v))
	case float64:
		s.span.SetAttributes(attribute.Float64(key, v))
	case []bool:
		s.span.SetAttributes(attribute.BoolSlice(key, v))
	case []string:
		s.span.SetAttributes(attribute.StringSlice(key, v))
	case []int:
		s.span.SetAttributes(attribute.IntSlice(key, v))
	case []int64:
		s.span.SetAttributes(attribute.Int64Slice(key, v))
	case []float64:
		s.span.SetAttributes(attribute.Float64Slice(key, v))
	default:
		slog.Default().Error("could not set a span attribute", "type", fmt.Sprintf("%T", value))
	}
}

// GetSpanContextString gets scope span context string
func (s *Scope) GetSpanContextString() string {
	return s.span.SpanContext().SpanID().String()
}

// NewChildScope creates new child Scope
func (s *Scope) NewChildScope(name string) *Scope {
	ctx, span := observability.Tracer().Start(s.Ctx, name)

	return newScope(ctx, span, s.baseLog)
}
