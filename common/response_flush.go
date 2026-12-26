package common

import "net/http"

// ResponseFlushError checks the entire chain after the outer writer flushes.
// Gin discards errors from the underlying connection, while a middleware
// buffer may have recorded an earlier write error of its own.
func ResponseFlushError(writer http.ResponseWriter) error {
	for writer != nil {
		if stored, ok := writer.(interface{ FlushError() error }); ok {
			if err := stored.FlushError(); err != nil {
				return err
			}
		}
		unwrapper, ok := writer.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		next := unwrapper.Unwrap()
		if next == writer {
			return nil
		}
		writer = next
	}
	return nil
}
