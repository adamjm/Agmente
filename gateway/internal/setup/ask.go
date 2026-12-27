package setup

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

// errNoAnswer is returned when the input ends before a question is answered. Setup never guesses an
// answer that changes something: the caller refuses and names the flag that gives the answer.
var errNoAnswer = errors.New("no answer")

// asker reads answers from the input, one line each. It works the same on a terminal and on a pipe.
type asker struct {
	in  *bufio.Reader
	out io.Writer
	// defaults lets a question that has a default take it when the input ends: --yes was given.
	defaults bool
	ended    bool // the input has ended: asking again would ask for ever
}

func newAsker(in io.Reader, out io.Writer) *asker {
	return &asker{in: bufio.NewReader(in), out: out}
}

// line prints the question with its default and reads one line. An empty answer is the default.
func (a *asker) line(question, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(a.out, "%s [%s]: ", question, def)
	} else {
		fmt.Fprintf(a.out, "%s: ", question)
	}
	text, err := a.in.ReadString('\n')
	a.ended = err != nil
	if err != nil && text == "" {
		fmt.Fprintln(a.out)
		if a.defaults && def != "" {
			return def, nil
		}
		return "", errNoAnswer
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return def, nil
	}
	return text, nil
}

// ask repeats a question until check accepts the answer. The reason check gives is said before the
// question is asked again, so a wrong answer is never a crash.
func (a *asker) ask(question, def string, check func(string) error) (string, error) {
	for {
		ans, err := a.line(question, def)
		if err != nil {
			return "", err
		}
		if check == nil {
			return ans, nil
		}
		if cerr := check(ans); cerr != nil {
			if a.ended {
				fmt.Fprintf(a.out, "  %v.\n", cerr)
				return "", errNoAnswer
			}
			fmt.Fprintf(a.out, "  %v. Please try again.\n", cerr)
			continue
		}
		return ans, nil
	}
}

// yesNo asks a yes-or-no question. Anything other than yes, y, no or n asks again.
func (a *asker) yesNo(question string, def bool) (bool, error) {
	hint := "y/N"
	if def {
		hint = "Y/n"
	}
	for {
		ans, err := a.line(question+" ["+hint+"]", "")
		if err != nil {
			return false, err
		}
		switch strings.ToLower(ans) {
		case "":
			return def, nil
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		}
		fmt.Fprintln(a.out, "  Please answer yes or no.")
	}
}
