package runtimekit

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
)

// ErrorClass normalizes LLM and transport errors across providers (OpenAI, Anthropic, Gemini, local bridges).
type ErrorClass string

const (
	ErrClassRateLimit       ErrorClass = "rate_limit"
	ErrClassContextOverflow ErrorClass = "context_overflow"
	ErrClassAuth            ErrorClass = "auth"
	ErrClassInvalidRequest  ErrorClass = "invalid_request"
	ErrClassTransient       ErrorClass = "transient"
	ErrClassContentFiltered ErrorClass = "content_filtered"
	ErrClassCancelled       ErrorClass = "cancelled"
)

// Retryable reports whether callers should retry with backoff or fail over to a backup endpoint.
func (c ErrorClass) Retryable() bool {
	return c == ErrClassRateLimit || c == ErrClassTransient
}

// ClassifyError maps HTTP status codes, provider response bodies, and Go errors into a unified ErrorClass.
func ClassifyError(statusCode int, body string, err error) ErrorClass {
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return ErrClassCancelled
		}
	}

	rawSignal := body
	if rawSignal == "" && err != nil {
		rawSignal = err.Error()
	}
	lower := strings.ToLower(rawSignal)

	if statusCode == 401 || statusCode == 403 {
		return ErrClassAuth
	}

	if statusCode == 429 || hasRateLimitSignal(lower) {
		return ErrClassRateLimit
	}

	if hasContentFilterSignal(rawSignal, lower) {
		return ErrClassContentFiltered
	}

	if statusCode == 413 || hasContextOverflowSignal(lower) {
		return ErrClassContextOverflow
	}

	if statusCode == 408 || statusCode == 529 || (statusCode >= 500 && statusCode <= 599) || hasTransientSignal(lower) {
		return ErrClassTransient
	}

	if statusCode == 0 && hasAuthSignal(lower) {
		return ErrClassAuth
	}

	if statusCode >= 400 && statusCode < 500 {
		return ErrClassInvalidRequest
	}

	if err != nil {
		lowerErr := strings.ToLower(err.Error())
		if strings.Contains(lowerErr, "context canceled") || strings.Contains(lowerErr, "context deadline exceeded") {
			return ErrClassCancelled
		}
		if isTransientTransportError(err, lowerErr) {
			return ErrClassTransient
		}
		return ErrClassTransient
	}

	return ErrClassInvalidRequest
}

func hasRateLimitSignal(lower string) bool {
	return strings.Contains(lower, "rate_limit_error") ||
		strings.Contains(lower, "rate_limit_exceeded") ||
		strings.Contains(lower, "resource_exhausted") ||
		strings.Contains(lower, "too many requests") ||
		strings.Contains(lower, "rate limit")
}

func hasContextOverflowSignal(lower string) bool {
	return strings.Contains(lower, "context_length_exceeded") ||
		strings.Contains(lower, "maximum context length") ||
		strings.Contains(lower, "context window") ||
		strings.Contains(lower, "prompt is too long") ||
		strings.Contains(lower, "input is too long") ||
		strings.Contains(lower, "too many tokens") ||
		strings.Contains(lower, "token limit") ||
		strings.Contains(lower, "tokens exceed") ||
		strings.Contains(lower, "maximum number of tokens") ||
		strings.Contains(lower, "exceeds the maximum") ||
		strings.Contains(lower, "exceeded the maximum") ||
		strings.Contains(lower, "reduce the length of the messages") ||
		strings.Contains(lower, "request too large") ||
		strings.Contains(lower, "payload too large")
}

func hasContentFilterSignal(raw, lower string) bool {
	return strings.Contains(lower, "content_filter") ||
		strings.Contains(lower, "content_filtered") ||
		strings.Contains(lower, "content_policy") ||
		strings.Contains(lower, "content_management_policy") ||
		strings.Contains(lower, "moderation_blocked") ||
		strings.Contains(lower, "blocked by safety") ||
		strings.Contains(lower, "safety_filter") ||
		strings.Contains(lower, "harm_category") ||
		strings.Contains(lower, "refusal") ||
		strings.Contains(raw, "SAFETY") ||
		strings.Contains(raw, "RECITATION")
}

func hasTransientSignal(lower string) bool {
	return strings.Contains(lower, "overloaded_error") ||
		strings.Contains(lower, "service_unavailable") ||
		strings.Contains(lower, "temporarily unavailable") ||
		strings.Contains(lower, "bad_gateway") ||
		strings.Contains(lower, "gateway_timeout") ||
		strings.Contains(lower, "internal_error") ||
		strings.Contains(lower, "server_error")
}

func hasAuthSignal(lower string) bool {
	return strings.Contains(lower, "invalid_api_key") ||
		strings.Contains(lower, "authentication_error") ||
		strings.Contains(lower, "permission_error") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "unauthenticated")
}

func isTransientTransportError(err error, lowerErr string) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	return strings.Contains(lowerErr, "connection refused") ||
		strings.Contains(lowerErr, "connection reset") ||
		strings.Contains(lowerErr, "broken pipe") ||
		strings.Contains(lowerErr, "tls handshake timeout") ||
		strings.Contains(lowerErr, "unexpected eof") ||
		strings.Contains(lowerErr, "timeout")
}
