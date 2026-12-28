package peerrun

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/hostload"
)

const (
	// KeepAlive is the longest pause between two frames.
	KeepAlive = 5 * time.Second
	// Lost is how long the other PC can be silent before it counts as gone.
	Lost = 4 * KeepAlive

	flushInterval = 200 * time.Millisecond
	flushSize     = 32 << 10
	maxFrame      = 1 << 20
)

// What a command can wait for before it starts.
const (
	WaitApproval = "approval"
	WaitFiles    = "files"
)

// Frame is one line of the answer to a request to run a command. An empty one
// only says that the other PC is still there. Refused or Results is the last.
type Frame struct {
	Waiting string   `json:"waiting,omitempty"`
	Seconds int      `json:"seconds,omitempty"` // Until the question closes.
	Missing int      `json:"missing,omitempty"` // Files that have not arrived yet.
	Files   []string `json:"files,omitempty"`   // Some of them.
	Started *Started `json:"started,omitempty"`
	Output  string   `json:"output,omitempty"`
	Refused *Refusal `json:"refused,omitempty"`
	Ended   *Ending  `json:"ended,omitempty"`
	Results *Results `json:"results,omitempty"`
}

type Started struct {
	Load           *hostload.Snapshot `json:"load,omitempty"`
	MemoryLimitMiB uint64             `json:"memory_limit_mib"`
	// Kept are files and directories that are deleted in the folder but not on
	// the PC that runs the command.
	Kept []string `json:"kept,omitempty"`
	// Changing are files that change faster than they arrive there.
	Changing []string `json:"changing,omitempty"`
}

// Refusal says why a command did not start.
type Refusal struct {
	Code string             `json:"code"`
	Load *hostload.Snapshot `json:"load,omitempty"`
	// Files that had not arrived in time, and some of their names.
	Missing int      `json:"missing,omitempty"`
	Files   []string `json:"files,omitempty"`
	// Detail is in English, for an agent.
	Detail string `json:"detail,omitempty"`
}

// Ending says how a command that started has ended.
type Ending struct {
	Reason        string  `json:"reason"`
	Code          int     `json:"code"`
	Seconds       float64 `json:"seconds"`
	CPUSeconds    float64 `json:"cpu_seconds"`
	PeakMemoryMiB uint64  `json:"peak_memory_mib"`
	MemoryLimited bool    `json:"memory_limited,omitempty"`
	// Left are programs that the command has not waited for.
	Left []string `json:"left,omitempty"`
	// Detail says in English who or what has stopped the command.
	Detail string `json:"detail,omitempty"`
}

// Results follows the end of a command, because reading what it has written can
// take longer than the command. The asking PC has the results once it has this
// state of the folder.
type Results struct {
	Sequence int64 `json:"sequence"`
	// Unread are files that the PC could not read after the command.
	Unread []string `json:"unread,omitempty"`
	// Problem says in English why the state is unknown.
	Problem string `json:"problem,omitempty"`
}

// Sender writes the frames of one request. Output is sent in batches. While the
// connection is slower than the command, the command waits, as it would for a
// slow terminal.
type Sender struct {
	line func([]byte) error // Writes a line and passes it on at once.

	mu      sync.Mutex
	decoder textDecoder
	text    []byte
	grown   bool // Since the last tick.
	sent    time.Time
	err     error
}

// NewSender takes the shell as well, because the output depends on it.
func NewSender(line func([]byte) error, shell string) *Sender {
	return &Sender{line: line, decoder: textDecoder{shell: shell}, sent: time.Now()}
}

func (s *Sender) Send(f Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.send(f)
}

func (s *Sender) send(f Frame) error {
	if s.err != nil {
		return s.err
	}
	data, err := json.Marshal(f)
	if err == nil {
		err = s.line(append(data, '\n'))
	}
	s.err, s.sent = err, time.Now()
	return err
}

// Write takes the raw output of the command.
func (s *Sender) Write(output []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text = append(s.text, s.decoder.lines(output)...)
	s.grown = true
	if len(s.text) >= flushSize {
		s.flush()
	}
	return len(output), s.err
}

// Keep sends collected output and signs of life until done. It returns early
// when the connection fails.
func (s *Sender) Keep(done <-chan struct{}) error {
	ticks := time.NewTicker(flushInterval)
	defer ticks.Stop()
	for {
		select {
		case <-done:
			return nil
		case <-ticks.C:
			if err := s.tick(); err != nil {
				return err
			}
		}
	}
}

func (s *Sender) tick() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.grown {
		// A line without an end, such as a question, is not going on.
		s.text = append(s.text, s.decoder.unfinished()...)
	}
	s.grown = false
	s.flush()
	if s.err == nil && time.Since(s.sent) >= KeepAlive-flushInterval {
		_ = s.send(Frame{})
	}
	return s.err
}

func (s *Sender) flush() {
	// A writer can supply more than one frame at once. Leave room for JSON
	// escapes and never split a UTF-8 character between frames.
	for rest := s.text; len(rest) > 0 && s.err == nil; {
		end := characterStart(rest, min(len(rest), flushSize))
		_ = s.send(Frame{Output: string(rest[:end])})
		rest = rest[end:]
	}
	s.text = s.text[:0]
}

// Finish sends the rest of the output before a frame.
func (s *Sender) Finish(f Frame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text = append(s.text, s.decoder.all()...)
	s.flush()
	return s.send(f)
}

// ErrLost means that the other PC ended the connection without a last frame.
var ErrLost = errors.New("the connection to the other PC was lost")

// Receive passes on each frame until the last. extend is called before each
// read and moves the deadline of the connection.
func Receive(r io.Reader, extend func(), frame func(Frame)) error {
	lines := bufio.NewScanner(r)
	lines.Buffer(nil, maxFrame)
	for {
		extend()
		if !lines.Scan() {
			return ErrLost
		}
		var f Frame
		if json.Unmarshal(lines.Bytes(), &f) != nil {
			return ErrLost
		}
		frame(f)
		if f.Refused != nil || f.Results != nil {
			return nil
		}
	}
}
