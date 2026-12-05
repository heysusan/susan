package application

import (
	"regexp"
	"sort"
)

// Masked replaces the value of a key that looks like a secret.
const Masked = "***"

// secretKey is what AWF itself treats as a secret in a key (SECRET_*, API_KEY*, PASSWORD*, TOKEN*), loosened to
// also catch the same words inside a longer name.
var secretKey = regexp.MustCompile(`(?i)(secret|api[_-]?key|passw(or)?d|token|credential)`)

// LooksLikeASecret tells whether the name of a key evokes a secret.
func LooksLikeASecret(key string) bool { return secretKey.MatchString(key) }

// MaskSecrets copies a map, replacing by *** the value of every key that looks like a secret, at any depth.
func MaskSecrets(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		switch {
		case LooksLikeASecret(k):
			out[k] = Masked
		default:
			if nested, ok := v.(map[string]any); ok {
				out[k] = MaskSecrets(nested)
			} else {
				out[k] = v
			}
		}
	}
	return out
}

// OrderSteps lists the steps in the order the flow reaches them from the initial step, following the links in a fixed
// order (on_success, on_failure, transitions, branches, body, on_complete); steps no link reaches come last, by name.
// A source gives its steps as an unordered set, so this is the only order there is to show.
func OrderSteps(initial string, steps map[string]map[string]any) []string {
	seen := map[string]bool{initial: true}
	order := []string{initial}
	for queue := []string{initial}; len(queue) > 0; queue = queue[1:] {
		for _, next := range links(steps[queue[0]]) {
			if steps[next] != nil && !seen[next] {
				seen[next] = true
				order = append(order, next)
				queue = append(queue, next)
			}
		}
	}
	var rest []string
	for name := range steps {
		if !seen[name] {
			rest = append(rest, name)
		}
	}
	sort.Strings(rest)
	return append(order, rest...)
}

func links(step map[string]any) []string {
	var out []string
	add := func(v any) {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	add(step["on_success"])
	add(step["on_failure"])
	switch transitions := step["transitions"].(type) {
	case []map[string]any: // translated from awf serve
		for _, t := range transitions {
			add(t["goto"])
		}
	case []any: // read from a YAML file
		for _, v := range transitions {
			if t, ok := v.(map[string]any); ok {
				add(t["goto"])
			}
		}
	}
	for _, key := range []string{"parallel", "body"} {
		if list, ok := step[key].([]any); ok {
			for _, v := range list {
				add(v)
			}
		}
	}
	add(step["on_complete"])
	return out
}
