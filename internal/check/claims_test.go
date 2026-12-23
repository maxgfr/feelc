package check_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/maxgfr/feelc/internal/check"
)

// A gate that checked nothing must not pass: every one of these used to give an empty or a partial report.
func TestParseFileRefuses(t *testing.T) {
	const good = `{"decision":"d","input":{"a":1},"expect":2}`
	for text, want := range map[string]string{
		`{"claim":[` + good + `]}`:                             `unknown field "claim"`,
		`{}`:                                                   "`claims` is missing",
		`{"claims":null}`:                                      "must be a list",
		`{"claims":[]}`:                                        "is empty",
		`{"claims":` + good + `}`:                              "must be a list",
		`{"claims":[` + good + `],"clams":[]}`:                 `unknown field "clams"`,
		`{"claims":[` + good + `],"claims":[]}`:                `"claims" is given twice`,
		`{"claims":[` + good + `]} {"claims":[]}`:              "after top-level value",
		`[` + good + `]`:                                       "expected a JSON object",
		`null`:                                                 "expected a JSON object",
		`{"claims":[` + good + `,{"expect":2}]}`:               "claim 2: `decision` is missing",
		`{"claims":[{"decision":"d","input":{}}]}`:             "claim 1: `expect` is missing",
		`{"claims":[{"decision":"d","expected":2}]}`:           `unknown field "expected"`,
		`{"claims":[{"decision":"d","expect":1,"inputs":{}}]}`: `unknown field "inputs"`,
		`{"claims":[{"decision":"d","expect":1,"input":{"a":1,"a":2}}]}`: `"a" is given twice`,
		`{"claims":[null]}`: "claim 1: expected a JSON object",
	} {
		if claims, err := check.ParseFile([]byte(text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\ngave %v, %v\nwant %s", text, claims, err, want)
		}
	}
}

func TestParseFile(t *testing.T) {
	claims, err := check.ParseFile([]byte(`{"claims":[{"desc":"x","decision":"d","input":{"a":1},"expect":9007199254740993},{"decision":"e","expect":null}]}`))
	if err != nil || len(claims) != 2 || claims[0].Expect != json.Number("9007199254740993") || claims[1].Expect != nil {
		t.Errorf("%+v %v", claims, err)
	}
}
