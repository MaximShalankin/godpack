package pins

import "errors"

// Ошибки контракта. HTTP/CLI-слой маппит их в error_code.
var (
	ErrNotFound           = errors.New("pins: пин не найден")
	ErrForbidden          = errors.New("pins: forbidden")
	ErrUnsupportedVersion = errors.New("pins: неподдерживаемая версия пина")
	ErrConflict           = errors.New("pins: конфликт idempotency key")
	ErrPayloadTooLarge    = errors.New("pins: payload больше лимита")
	ErrLimited            = errors.New("pins: превышен лимит")
	ErrLoop               = errors.New("pins: превышен бюджет цепочки (возможна петля)")
	ErrNoProvider         = errors.New("pins: нет провайдера")
	ErrBadRequest         = errors.New("pins: неверный запрос")
	// ErrUnsupported — транспорт не поддерживает запрошенное (
	// P1a): адрес/возможность вне компетенции провайдера; не имитируется.
	ErrUnsupported = errors.New("pins: не поддерживается транспортом")
)

// ErrorCode — стабильный машинный код ошибки.
func ErrorCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrForbidden):
		return "forbidden"
	case errors.Is(err, ErrUnsupportedVersion):
		return "unsupported_pin_version"
	case errors.Is(err, ErrConflict):
		return "conflict"
	case errors.Is(err, ErrPayloadTooLarge):
		return "payload_too_large"
	case errors.Is(err, ErrLimited):
		return "limited"
	case errors.Is(err, ErrLoop):
		return "loop"
	case errors.Is(err, ErrNoProvider):
		return "no_provider"
	case errors.Is(err, ErrUnsupported):
		return "unsupported"
	default:
		return "bad_request"
	}
}
