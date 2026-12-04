package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Well-known server error codes from GameRuleException and AuctionBidFilter.
const (
	ErrCodeWrongPhase           = "WRONG_PHASE"
	ErrCodeGameReset            = "GAME_RESET"
	ErrCodeBidRateLimited       = "BID_RATE_LIMITED"
	ErrCodeContractLimit        = "CONTRACT_LIMIT"
	ErrCodeDisplayNameTaken     = "DISPLAY_NAME_TAKEN"
	ErrCodeOutsideGameMap       = "OUTSIDE_GAME_MAP"
	ErrCodeOutsideGame          = "OUTSIDE_GAME"
	ErrCodeNotParticipant       = "NOT_PARTICIPANT"
	ErrCodeInvalidAPIKey        = "INVALID_API_KEY"
	ErrCodeNoOpenRound          = "NO_OPEN_ROUND"
	ErrCodeWrongRound           = "WRONG_ROUND"
	ErrCodeRoundClosed          = "ROUND_CLOSED"
	ErrCodeRoundExpired         = "ROUND_EXPIRED"
	ErrCodeStoreLimitReached    = "STORE_LIMIT_REACHED"
	ErrCodeBidTooLow            = "BID_TOO_LOW"
	ErrCodeBidOutOfRange        = "BID_OUT_OF_RANGE"
	ErrCodeAlreadyLeading       = "ALREADY_LEADING"
	ErrCodeInsufficientFunds    = "INSUFFICIENT_FUNDS"
	ErrCodeStreamReconnectLimit = "STREAM_RECONNECT_LIMIT"
	ErrCodeStreamBusy           = "STREAM_BUSY"
	ErrCodeStreamCapacity       = "STREAM_CAPACITY"
)

// APIError represents a non-2xx HTTP response returned by the game server.
type APIError struct {
	Method      string
	Path        string
	StatusCode  int
	Code        string
	Message     string
	FieldErrors map[string]string
	RetryAfter  time.Duration
	LimitBudget string
	RawBody     string
}

func (e *APIError) Error() string {
	var parts []string
	parts = append(parts, fmt.Sprintf("%s %s: HTTP %d", e.Method, e.Path, e.StatusCode))
	if e.Code != "" {
		parts = append(parts, e.Code)
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	} else if len(e.FieldErrors) > 0 {
		parts = append(parts, fmt.Sprintf("validation errors: %v", e.FieldErrors))
	}
	if e.RetryAfter > 0 {
		parts = append(parts, fmt.Sprintf("retryAfter=%s", e.RetryAfter))
	}
	return strings.Join(parts, ": ")
}

// IsRateLimited reports whether the error is an HTTP 429 Too Many Requests response.
func (e *APIError) IsRateLimited() bool { return e.StatusCode == http.StatusTooManyRequests }

// IsWrongPhase reports whether the action was rejected due to an incompatible game phase.
func (e *APIError) IsWrongPhase() bool { return e.Code == ErrCodeWrongPhase }

// IsGameReset reports whether the server indicated a game reset occurred mid-request.
func (e *APIError) IsGameReset() bool { return e.Code == ErrCodeGameReset }

// IsUnauthorized reports whether authentication failed (HTTP 401).
func (e *APIError) IsUnauthorized() bool { return e.StatusCode == http.StatusUnauthorized }

// IsForbidden reports whether the team is not allowed to perform the action (HTTP 403).
func (e *APIError) IsForbidden() bool { return e.StatusCode == http.StatusForbidden }

// AsAPIError extracts an *APIError from err if present.
func AsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}

// HasErrorCode checks whether err is an *APIError with the specified server code.
func HasErrorCode(err error, code string) bool {
	apiErr, ok := AsAPIError(err)
	return ok && apiErr.Code == code
}

// parseAPIError decodes structured server error payloads and rate-limit headers.
func parseAPIError(method, path string, resp *http.Response, body []byte) *APIError {
	apiErr := &APIError{
		Method:      method,
		Path:        path,
		StatusCode:  resp.StatusCode,
		LimitBudget: resp.Header.Get("X-Limit-Budget"),
		RawBody:     strings.TrimSpace(string(body)),
	}

	var payload struct {
		Code         string            `json:"code"`
		Error        string            `json:"error"`
		Errors       map[string]string `json:"errors"`
		RetryAfterMs *int64            `json:"retryAfterMs"`
	}
	if len(body) > 0 && json.Unmarshal(body, &payload) == nil {
		apiErr.Code = payload.Code
		apiErr.Message = payload.Error
		apiErr.FieldErrors = payload.Errors
		if payload.RetryAfterMs != nil && *payload.RetryAfterMs > 0 {
			apiErr.RetryAfter = time.Duration(*payload.RetryAfterMs) * time.Millisecond
		}
	}

	// Fall back to Retry-After header (seconds) if retryAfterMs was not provided in JSON.
	if apiErr.RetryAfter == 0 {
		if header := strings.TrimSpace(resp.Header.Get("Retry-After")); header != "" {
			if secs, err := strconv.Atoi(header); err == nil && secs > 0 {
				apiErr.RetryAfter = time.Duration(secs) * time.Second
			} else if t, err := http.ParseTime(header); err == nil {
				if d := time.Until(t); d > 0 {
					apiErr.RetryAfter = d
				}
			}
		}
	}

	if apiErr.Message == "" && apiErr.RawBody != "" && len(apiErr.FieldErrors) == 0 {
		apiErr.Message = apiErr.RawBody
	}
	return apiErr
}
