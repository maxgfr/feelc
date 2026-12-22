package service_test

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"encoding/json"
	"github.com/maxgfr/feelc/internal/loader"
)

// Every route that evaluates: extra fields are left out and the answer has the same fields as without them;
// a likely typo and the name of a decision are refused.
func TestUnknownInputsOverHTTP(t *testing.T) {
	src, err := os.ReadFile("../../examples/credit/credit.rules")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := loader.Compile(src); err != nil {
		t.Fatal(err)
	}
	h := creditHandler(t)
	quoted, _ := json.Marshal(string(src))
	const fields = `"credit_score":700,"monthly_debt":1500,"age":40`
	for name, route := range map[string][3]string{
		"decision": {"/v1/decisions/eligibility", "", ""},
		"explain":  {"/v1/decisions/eligibility/explain", "", ""},
		"evaluate": {"/v1/evaluate", `{"decision":"eligibility","input":`, "}"},
		"run":      {"/v1/run", `{"rules":` + string(quoted) + `,"decision":"eligibility","full":true,"input":`, "}"},
	} {
		post := func(input string) (int, string) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, localRequest("POST", route[0], strings.NewReader(route[1]+input+route[2])))
			return rec.Code, rec.Body.String()
		}
		keys := func(body string) int {
			var m map[string]any
			if err := json.Unmarshal([]byte(body), &m); err != nil {
				t.Fatal(err)
			}
			return len(m)
		}
		_, plain := post("{" + fields + `,"annual_income":60000}`)
		if code, body := post("{" + fields + `,"annual_income":60000,"id":7,"address":{"city":"x"}}`); code != 200 || keys(body) != keys(plain) {
			t.Errorf("%s, extra fields: %d %s", name, code, body)
		}
		if code, body := post("{" + fields + `,"anual_income":60000}`); code != 422 || !strings.Contains(body, `did you mean \"annual_income\"?`) {
			t.Errorf("%s, typo: %d %s", name, code, body)
		}
		if code, body := post("{" + fields + `,"annual_income":60000,"dti":0}`); code != 422 || !strings.Contains(body, "is a decision") {
			t.Errorf("%s, decision: %d %s", name, code, body)
		}
	}
}
