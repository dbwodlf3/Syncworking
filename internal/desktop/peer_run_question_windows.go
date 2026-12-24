package desktop

import (
	"fmt"
	"strconv"
	"time"
	"unicode/utf8"
)

// text leaves out the folder and the command when no command has caused the question.
func (q commandLabels) text(peer secretPeer, offer runOffer, command string, closes time.Time) string {
	device := quoted(peer.name)
	if peer.computer != "" {
		device += fmt.Sprintf(" (%s: %s)", q.computer, quoted(peer.computer))
	}
	if peer.sharedName {
		device += "\n" + q.sharedName
	}
	text := fmt.Sprintf("%s\n\n%s\n\n%s\n\n%s: %s\n%s: %s\n%s: %s", q.ask, q.effect, fmt.Sprintf(q.advice, closes.Format(time.TimeOnly)),
		q.device, device, q.id, offer.From, q.project, quoted(peer.project))
	if command == "" {
		return text
	}
	first, rest := quote(command, 300)
	text += fmt.Sprintf("\n%s: %s\n%s: %s", q.folder, quoted(peer.folder), q.command, first)
	if rest > 0 {
		text += " (" + fmt.Sprintf(q.more, rest) + ")"
	}
	return text
}

// quote shows a text of another PC with at most limit characters and tells how
// many it leaves out. A long one would push the buttons off the screen, and one
// unprintable character takes ten.
func quote(text string, limit int) (shown string, rest int) {
	characters := []rune(text)
	n := min(len(characters), limit)
	for {
		shown = strconv.Quote(string(characters[:n]))
		if utf8.RuneCountInString(shown) <= limit+2 {
			return shown, len(characters) - n
		}
		n--
	}
}

func quoted(text string) string {
	shown, _ := quote(text, 100)
	return shown
}
