package ir

import (
	"fmt"
	"sort"
	"strings"
)

// Inputs converts the raw (JSON-ish) inputs of an evaluation of decision into typed Values. Every way to
// evaluate goes through it. It is strict where a mistake would give a wrong answer without a word
// (ADR 0003):
//   - an input of another type than declared is an error: the string "true" for a boolean would match no
//     cell and fall to the `default` line. An ISO string is a date or a duration; null stays null;
//   - the name of a decision is an error: the value would replace what the model computes;
//   - a name the model does not have is an error when an input that the decision needs is missing, which
//     makes it a likely typo. Otherwise it is an extra field of the caller's record, and it is left out
//     (UnknownInputs lists those).
func Inputs(cm *CompiledModel, decision string, raw map[string]any) (map[string]Value, error) {
	out := make(map[string]Value, len(raw))
	for _, name := range sortedNames(raw) { // sorted: with several bad inputs, always report the same one
		t, ok := cm.Inputs[name]
		if !ok {
			if _, ok := cm.Decision(name); ok {
				return nil, fmt.Errorf("input %q: this is a decision, which the model computes: give its inputs instead", name)
			}
			continue
		}
		v, err := FromAny(raw[name])
		if err == nil && v.Tag != TagNull {
			v, err = Coerce(t, v)
		}
		if err != nil {
			return nil, fmt.Errorf("input %q: %w", name, err)
		}
		out[name] = v
	}
	if unknown := UnknownInputs(cm, raw); len(unknown) > 0 {
		if err := checkTypo(cm, decision, raw, unknown); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// UnknownInputs lists, sorted, the names of raw that are neither an input nor a decision of the model.
func UnknownInputs(cm *CompiledModel, raw map[string]any) []string {
	var out []string
	for _, name := range sortedNames(raw) {
		_, isInput := cm.Inputs[name]
		if _, isDecision := cm.Decision(name); !isInput && !isDecision {
			out = append(out, name)
		}
	}
	return out
}

// checkTypo refuses unknown names when the decision lacks an input. It names the pair that looks most alike:
// a record can hold a typo among fields that have nothing to do with the model.
func checkTypo(cm *CompiledModel, decision string, raw map[string]any, unknown []string) error {
	required, err := cm.RequiredInputs(decision)
	if err != nil {
		return err
	}
	var missing []string
	for _, name := range required {
		if _, ok := raw[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	name, near, best := unknown[0], "", -1
	for _, u := range unknown {
		for _, m := range missing {
			if d := editDistance(strings.ToLower(u), strings.ToLower(m)); best < 0 || d < best {
				name, near, best = u, m, d
			}
		}
	}
	hint := ""
	if best <= max(2, len(near)/3) {
		hint = fmt.Sprintf(": did you mean %q?", near)
	}
	quoted := make([]string, len(missing))
	for i, m := range missing {
		quoted[i] = fmt.Sprintf("%q", m)
	}
	return fmt.Errorf("input %q: the model has no such input, and decision %q lacks %s%s",
		name, decision, strings.Join(quoted, ", "), hint)
}

// editDistance is the number of characters to add, remove or replace to turn a into b.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	row := make([]int, len(rb)+1)
	for j := range row {
		row[j] = j
	}
	for i, x := range ra {
		diagonal := row[0]
		row[0] = i + 1
		for j, y := range rb {
			cost := diagonal
			if x != y {
				cost++
			}
			diagonal = row[j+1]
			row[j+1] = min(cost, row[j]+1, row[j+1]+1)
		}
	}
	return row[len(rb)]
}

func sortedNames(m map[string]any) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
