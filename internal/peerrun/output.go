package peerrun

import "unicode/utf8"

// Output keeps the last part of a text that keeps growing. Offsets count bytes
// from its beginning, so a reader can go on where it stopped.
type Output struct {
	limit   int
	kept    []byte
	dropped int64 // Bytes before the kept part.
}

func NewOutput(limit int) *Output { return &Output{limit: limit} }

func (o *Output) Append(text string) {
	o.kept = append(o.kept, text...)
	// Dropping a quarter at once avoids moving the text for each line.
	if len(o.kept) > o.limit+o.limit/4 {
		n := characterStart(o.kept, len(o.kept)-o.limit)
		o.kept = append(o.kept[:0], o.kept[n:]...)
		o.dropped += int64(n)
	}
}

// Size is the length of the whole text, including what is no longer kept.
func (o *Output) Size() int64 { return o.dropped + int64(len(o.kept)) }

// From returns up to limit bytes that follow offset, and where they start. That
// is later than offset when the text there is no longer kept.
func (o *Output) From(offset int64, limit int) (text string, start int64) {
	first := characterStart(o.kept, int(min(max(offset-o.dropped, 0), int64(len(o.kept)))))
	end := len(o.kept)
	if end-first > limit {
		end = first + limit
		for end > first && !utf8.RuneStart(o.kept[end]) {
			end--
		}
	}
	return string(o.kept[first:end]), o.dropped + int64(first)
}

// Tail returns up to limit bytes from the end, and where they start.
func (o *Output) Tail(limit int) (text string, start int64) {
	return o.From(o.Size()-int64(limit), limit)
}

func characterStart(text []byte, n int) int {
	for n < len(text) && !utf8.RuneStart(text[n]) {
		n++
	}
	return n
}
