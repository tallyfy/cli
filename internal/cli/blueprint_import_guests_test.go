package cli

import "testing"

// The API names the guest it refuses in a sentence, with or without quotes.
func TestFirstNamed(t *testing.T) {
	guests := []string{"Pat@acme.example", "kim@acme.example"}
	for text, want := range map[string]string{
		`"kim@acme.example" is not a valid email address.`:                 "kim@acme.example",
		"You cannot add kim@acme.example as a guest, see pat@acme.example": "kim@acme.example",
		"We could not invite pat@acme.example.":                            "Pat@acme.example",
		"Refused: (kim@acme.example)":                                      "kim@acme.example",
		"kim@acme.example":                                                 "kim@acme.example",
		"ann.kim@acme.example is a member":                                 "",
		"kim@acme.example.org is a member":                                 "",
		"Invalid email address":                                            "",
		"":                                                                 "",
	} {
		if got := firstNamed(text, guests); got != want {
			t.Errorf("%q names %q, want %q", text, got, want)
		}
	}
}
