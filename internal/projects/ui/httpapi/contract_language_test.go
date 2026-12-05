package httpapi_test

import (
	"bufio"
	"os"
	"strings"
	"testing"
	"unicode"
)

// frenchWords are the French function words that the check of task 1.1 looks for, as whole words.
var frenchWords = map[string]bool{
	"le": true, "la": true, "les": true, "des": true, "du": true, "une": true, "est": true,
	"pour": true, "avec": true, "dans": true, "qui": true, "sont": true, "pas": true,
}

// frenchLetters are the accented letters that the check of task 1.1 looks for, in lower case.
const frenchLetters = "éèêàçùûôî"

// frenchWordsOf returns the words of line that read as French, split as grep -w splits them.
func frenchWordsOf(line string) []string {
	var found []string
	words := strings.FieldsFunc(line, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
	for _, w := range words {
		lower := strings.ToLower(w)
		if frenchWords[lower] || strings.ContainsAny(lower, frenchLetters) {
			found = append(found, w)
		}
	}
	return found
}

// TestContractsAreWrittenInEnglish checks design D0 of change dashboard-backlog: no description, summary, title or
// example of the HTTP and realtime contracts is left in French.
func TestContractsAreWrittenInEnglish(t *testing.T) {
	for _, path := range []string{"../../../../api/openapi.yaml", "../../../../api/asyncapi.yaml"} {
		t.Run(strings.TrimPrefix(path, "../../../../"), func(t *testing.T) {
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			scanner := bufio.NewScanner(f)
			scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
			french := 0
			for n := 1; scanner.Scan(); n++ {
				if words := frenchWordsOf(scanner.Text()); len(words) > 0 {
					french++
					if french <= 20 {
						t.Errorf("line %d reads as French (%s): %s", n, strings.Join(words, ", "), strings.TrimSpace(scanner.Text()))
					}
				}
			}
			if err := scanner.Err(); err != nil {
				t.Fatal(err)
			}
			if french > 0 {
				t.Errorf("%d lines read as French", french)
			}
		})
	}
}
