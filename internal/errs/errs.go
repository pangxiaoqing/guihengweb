package errs

import "errors"

var (
	ErrNotFound   = errors.New("not found")
	ErrForbidden  = errors.New("forbidden")
	ErrValidation = errors.New("validation error")
	// ErrRateLimited 表示请求过于频繁（询盘防滥用），映射为 HTTP 429。
	ErrRateLimited = errors.New("rate limited")
)
