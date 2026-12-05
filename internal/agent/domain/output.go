package domain

import (
	"strings"
	"unicode/utf8"
)

const (
	// MaxOutputLines et MaxOutputBytes bornent la fin de la sortie d'une étape en échec que l'agent remet.
	MaxOutputLines = 40
	MaxOutputBytes = 4096
	// MinSecretLength : une valeur plus courte n'est pas masquée, elle effacerait des mots ordinaires (« main »).
	MinSecretLength = 8
	masked          = "[masqué]"
)

// FailureOutput rend la fin de la sortie d'une étape en échec : stdout puis stderr, chaque secret remplacé par « [masqué] »,
// puis coupée aux MaxOutputLines dernières lignes et aux MaxOutputBytes derniers octets, sur une frontière de caractère, en
// UTF-8 valide. Le masquage précède la coupe : un secret coupé à la frontière ne fuit pas en partie.
func FailureOutput(stdout, stderr string, secrets []string) string {
	text := strings.ToValidUTF8(stdout+stderr, "�")
	for _, s := range secrets {
		if len(s) >= MinSecretLength {
			text = strings.ReplaceAll(text, s, masked)
		}
	}
	body := strings.TrimRight(text, "\n")
	if lines := strings.Split(body, "\n"); len(lines) > MaxOutputLines {
		text = strings.Join(lines[len(lines)-MaxOutputLines:], "\n") + text[len(body):]
	}
	if len(text) > MaxOutputBytes {
		text = text[len(text)-MaxOutputBytes:]
		for len(text) > 0 && !utf8.RuneStart(text[0]) {
			text = text[1:]
		}
	}
	return text
}
