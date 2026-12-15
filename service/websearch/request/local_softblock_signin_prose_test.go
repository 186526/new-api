package request

import (
	"strings"
	"testing"
)

// A wall titled "Sign in to <site>" is told from a page that explains a sign-in by
// what the page writes between its heading and its form. localSignInProseMax is the
// line: a wall puts the heading and then the field (the live github.com/login
// writes nothing above its form), while a page explaining the sign-in writes the
// explanation there. Both sides are pinned with literal sizes, because a bound that
// decides a verdict and that no test notices is how an earlier round's wall
// survived.
func TestLocalFetchPinsTheSignInProseBoundFromBothSides(t *testing.T) {
	page := func(paragraphs ...string) string {
		var body strings.Builder
		body.WriteString(`<h1>Sign in to Acme</h1>`)
		for _, paragraph := range paragraphs {
			body.WriteString(`<p>` + paragraph + `</p>`)
		}
		body.WriteString(`<form><input type="text" name="user">` +
			`<input type="password" name="pass"><button>Sign in</button></form>`)
		return `<html><head><title>Sign in to Acme</title></head><body>` +
			body.String() + `</body></html>`
	}

	// The wall: the heading names the site and nothing is written above the form.
	if _, err := extractLocalHTML([]byte(page()), mustParseTestURL(t, "https://example.test/")); err == nil {
		t.Fatal("a wall titled after the site, with no writing above its form, was served")
	}

	// The page explaining the sign-in: two sentences of its own sit above the form,
	// well past the bound, so the prefix does not make it a wall.
	explained := page(
		"Sign in to the Acme portal with the account your administrator created for you.",
		"The field below is the one the portal asks for, and the password is the one you set on first use.",
	)
	if _, err := extractLocalHTML([]byte(explained), mustParseTestURL(t, "https://example.test/")); err != nil {
		t.Fatalf("a page that explains the sign-in above its form was refused: %v", err)
	}
}
