//go:build !hookjs_wasi

package hookjs

func transformSource(source string) (string, error) { return source, nil }
