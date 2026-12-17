package domain

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxOutputLines et MaxOutputBytes bornent la sortie d'une étape en échec que l'agent remet.
	MaxOutputLines = 40
	MaxOutputBytes = 4096
	// MaxFailureLines et MaxFailureBytes bornent les lignes d'échec gardées devant la fin de la sortie, quand celle-ci les coupe.
	MaxFailureLines = 10
	MaxFailureBytes = 1024
	// MinSecretLength : une valeur plus courte n'est pas masquée, elle effacerait des mots ordinaires (« main »).
	MinSecretLength = 8
	masked          = "[masqué]"
	elision         = "[…]\n"
)

// failureLine reconnaît la ligne d'un test en échec : go test (« --- FAIL: », « FAIL »), vitest (« FAIL », « × »), node --test
// (« not ok »).
var failureLine = regexp.MustCompile(`^\s*(--- FAIL:|FAIL\b|not ok\b|[×✗] )`)

// FailureOutput rend la sortie d'une étape en échec : stdout puis stderr, chaque secret remplacé par « [masqué] », puis coupée
// aux MaxOutputLines dernières lignes et aux MaxOutputBytes derniers octets, sur une frontière de caractère, en UTF-8 valide.
// Quand la coupe ôte des lignes d'échec, au plus MaxFailureLines d'entre elles (MaxFailureBytes octets), avec les lignes
// indentées qui suivent un « --- FAIL: », passent devant la fin, suivies de « […] », dans les mêmes bornes : le rapport d'un
// test peut précéder de loin la fin de la sortie. Le masquage précède la coupe : un secret coupé à la frontière ne fuit pas
// en partie.
func FailureOutput(stdout, stderr string, secrets []string) string {
	text := strings.ToValidUTF8(stdout+stderr, "�")
	for _, s := range secrets {
		if len(s) >= MinSecretLength {
			text = strings.ReplaceAll(text, s, masked)
		}
	}
	end := tail(text, MaxOutputLines, MaxOutputBytes)
	head := failures(text[:len(text)-len(end)])
	if head == "" {
		return end
	}
	head += elision
	return head + tail(text, MaxOutputLines-strings.Count(head, "\n"), MaxOutputBytes-len(head))
}

// tail rend la fin de text : ses lines dernières lignes, puis ses bytes derniers octets, sur une frontière de caractère.
func tail(text string, lines, bytes int) string {
	body := strings.TrimRight(text, "\n")
	if all := strings.Split(body, "\n"); len(all) > lines {
		text = strings.Join(all[len(all)-lines:], "\n") + text[len(body):]
	}
	if len(text) > bytes {
		text = text[len(text)-bytes:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
	}
	return text
}

// failures rend les lignes d'échec de cut, chacune suivie d'un saut de ligne, dans les bornes MaxFailureLines et
// MaxFailureBytes ; la ligne qui dépasse est coupée sur une frontière de caractère, et la liste s'arrête là.
func failures(cut string) string {
	var out strings.Builder
	kept, inFail := 0, false
	for _, line := range strings.Split(cut, "\n") {
		continued := inFail && strings.HasPrefix(line, "    ")
		inFail = strings.HasPrefix(strings.TrimSpace(line), "--- FAIL:") || continued
		if !continued && !failureLine.MatchString(line) {
			continue
		}
		if kept == MaxFailureLines {
			break
		}
		room := MaxFailureBytes - out.Len() - 1
		if len(line) > room {
			for room > 0 && !utf8.RuneStart(line[room]) {
				room--
			}
			if room > 0 {
				out.WriteString(line[:room] + "\n")
			}
			break
		}
		out.WriteString(line + "\n")
		kept++
	}
	return out.String()
}
