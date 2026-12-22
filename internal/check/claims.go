package check

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/maxgfr/feelc/internal/strictjson"
)

// ParseFile reads a claims file: one object {"claims": [...]}, nothing else.
func ParseFile(data []byte) ([]Claim, error) {
	doc, err := strictjson.ParseObject(data)
	if err != nil {
		return nil, fmt.Errorf("invalid claims: %w", err)
	}
	if err := onlyKeys(doc, "claims"); err != nil {
		return nil, fmt.Errorf("invalid claims: %w", err)
	}
	var texts []json.RawMessage
	if raw := doc.Get("claims"); raw != nil {
		if err := json.Unmarshal(raw, &texts); err != nil || texts == nil {
			return nil, errors.New("invalid claims: `claims` must be a list of claims")
		}
	}
	return ParseClaims(texts)
}

// ParseClaims reads the list of claims, nil when there was none. A gate that has nothing to check, or that skips what it does not
// understand, would pass without having checked anything: a missing or empty list, a claim without a
// decision or an expected value, and an unknown field are errors.
func ParseClaims(texts []json.RawMessage) ([]Claim, error) {
	if texts == nil {
		return nil, errors.New("invalid claims: `claims` is missing")
	}
	if len(texts) == 0 {
		return nil, errors.New("invalid claims: `claims` is empty, there is nothing to check")
	}
	claims := make([]Claim, len(texts))
	for i, text := range texts {
		if err := parseClaim(text, &claims[i]); err != nil {
			return nil, fmt.Errorf("invalid claims: claim %d: %w", i+1, err)
		}
	}
	return claims, nil
}

func parseClaim(text json.RawMessage, c *Claim) error {
	o, err := strictjson.ParseObject(text)
	if err != nil {
		return err
	}
	if err := onlyKeys(o, "desc", "decision", "input", "expect"); err != nil {
		return err
	}
	if err := strictjson.Unmarshal(text, c); err != nil {
		return err
	}
	if c.Decision == "" {
		return errors.New("`decision` is missing")
	}
	if o.Get("expect") == nil {
		return errors.New("`expect` is missing (write null to expect no result)")
	}
	return nil
}

func onlyKeys(o *strictjson.Object, known ...string) error {
	for _, key := range o.Keys() {
		found := false
		for _, k := range known {
			found = found || k == key
		}
		if !found {
			return fmt.Errorf("unknown field %q (known: %s)", key, strings.Join(known, ", "))
		}
	}
	return nil
}
