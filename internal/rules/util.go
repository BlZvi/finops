package rules

import "errors"

func asAPI[T any](err error, target *T) bool { return errors.As(err, target) }
