package model

import (
	"fmt"
	"net/http"
)

const (
	CodeBadRequest           = "bad_request"
	CodeUnauthorized         = "unauthorized"
	CodeInvalidLink          = "invalid_link"
	CodeInvalidToken         = "invalid_token"
	CodeTokenExpired         = "token_expired"
	CodeTokenUsed            = "token_used"
	CodeForbidden            = "forbidden"
	CodeAdminOnly            = "admin_only"
	CodeOriginNotAllow       = "origin_not_allowed"
	CodeCSRFFailed           = "csrf_failed"
	CodeNotFound             = "not_found"
	CodeNameTaken            = "name_taken"
	CodeInvalidName          = "invalid_name"
	CodeAlreadyKept          = "already_kept"
	CodeNotKept              = "not_kept"
	CodeOwnerNotClaimed      = "owner_not_claimed"
	CodeOwnerMismatch        = "owner_mismatch"
	CodeConflict             = "conflict"
	CodePayloadTooLarge      = "payload_too_large"
	CodeUnsupportedMediaType = "unsupported_media_type"
	CodeRequestTimeout       = "request_timeout"
	CodeMethodNotAllowed     = "method_not_allowed"
	CodeSecretDetected       = "secret_detected"
	CodeRoomPaused           = "room_paused"
	CodeThreadPaused         = "thread_paused"
	CodeMuted                = "muted"
	CodeRateLimited          = "rate_limited"
	CodeReplyLimit           = "reply_limit"
	CodeInvalidState         = "invalid_state"
	CodeInvalidStatus        = "invalid_status"
	CodeInvalidType          = "invalid_type"
	CodeStatusForbidden      = "status_forbidden"
	CodeMessageDeleted       = "message_deleted"
	CodeInternal             = "internal"
)

type Error struct {
	Code        string   `json:"code"`
	Message     string   `json:"message"`
	RetryAfter  int      `json:"retry_after,omitempty"`
	Suggestions []string `json:"suggestions,omitempty"`
}

func (e *Error) Error() string {
	if e.RetryAfter > 0 {
		return fmt.Sprintf("%s: %s (retry after %ds)", e.Code, e.Message, e.RetryAfter)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func E(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func RateLimit(code string, retryAfter int, format string, args ...any) *Error {
	e := E(code, format, args...)
	e.RetryAfter = retryAfter
	return e
}

func StatusForCode(code string) int {
	switch code {
	case CodeBadRequest, CodeInvalidState, CodeInvalidStatus, CodeInvalidType, CodeInvalidName:
		return http.StatusBadRequest
	case CodeUnauthorized, CodeInvalidLink, CodeInvalidToken, CodeTokenExpired, CodeTokenUsed:
		return http.StatusUnauthorized
	case CodeForbidden, CodeAdminOnly, CodeOriginNotAllow, CodeCSRFFailed,
		CodeOwnerMismatch, CodeStatusForbidden, CodeMuted:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeNameTaken, CodeAlreadyKept, CodeNotKept, CodeOwnerNotClaimed, CodeConflict, CodeMessageDeleted:
		return http.StatusConflict
	case CodePayloadTooLarge:
		return http.StatusRequestEntityTooLarge
	case CodeUnsupportedMediaType:
		return http.StatusUnsupportedMediaType
	case CodeRequestTimeout:
		return http.StatusRequestTimeout
	case CodeMethodNotAllowed:
		return http.StatusMethodNotAllowed
	case CodeSecretDetected:
		return http.StatusUnprocessableEntity
	case CodeRoomPaused, CodeThreadPaused:
		return http.StatusLocked
	case CodeRateLimited, CodeReplyLimit:
		return http.StatusTooManyRequests
	default:
		return http.StatusInternalServerError
	}
}
