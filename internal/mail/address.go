package mail

import (
	netmail "net/mail"
	"strings"
)

// ParseAddressList reads addresses the way a user types them into a To or
// Cc field, comma-separated: "a@example.com, John Doe <john.doe@example.org>".
// Names with commas must be quoted ("Doe, John" <john@example.com>). An empty
// or blank string gives an empty list.
func ParseAddressList(s string) ([]Address, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	list, err := netmail.ParseAddressList(s)
	if err != nil {
		return nil, err
	}
	out := make([]Address, len(list))
	for i, a := range list {
		out[i] = Address{Name: a.Name, Email: a.Address}
	}
	return out, nil
}
