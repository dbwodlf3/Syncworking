package handoff

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// A reason says where automatic work stands or why it ended. The window shows
// the code in the user's language. Agents and versions without codes read the
// English note. The part of the code before the dot is the state.
type reason struct {
	code   string
	note   string
	params map[string]string
}

func (r reason) Error() string { return r.note }

func (r reason) Is(target error) bool {
	other, ok := target.(reason)
	return ok && r.code == other.code && r.note == other.note
}

func (r reason) state() string {
	state, _, _ := strings.Cut(r.code, ".")
	return state
}

// status is the state that versions without codes accept in a report.
func (r reason) status() string {
	switch state := r.state(); state {
	case "waiting", "issue":
		return "issue"
	case "working", "completed":
		return state
	}
	return "declined"
}

func fixed(code, note string) reason { return reason{code: code, note: note} }

// reason is the state of a request as its report describes it.
func (d Detail) reason() reason {
	return reason{code: d.Report.Code, note: d.Report.Note, params: d.Report.Params}
}

var (
	sessionStarting = fixed("working.agent", "Starting a new agent session on the selected account.")
	sessionWaiting  = fixed("working.helper", "Waiting for the specialist session.")
	sessionFailed   = fixed("failed.agent", "The agent session failed or returned no usable result. No automatic retry.")
	sessionStopped  = fixed("interrupted.agent", "The session was interrupted. Check the partial work before starting a new one.")
	sessionDisabled = fixed("declined.account", "The account or folder no longer permits this session.")
	sessionBusy     = fixed("declined.capacity", "The account or host no longer has enough capacity.")
	sessionTimeout  = fixed("timed-out.agent", "The session reached the receiving PC's time limit.")
	waitingInputs   = fixed("waiting.inputs", "Waiting for the exact input files to arrive on the receiving PC.")

	checkingInputs   = fixed("working.checking", "Received on the assigned PC. Checking the declared inputs.")
	preparingProgram = fixed("working.preparing", "Preparing the registered program on the receiving PC.")
	runningProgram   = fixed("working.running", "The registered program is running on the receiving PC.")
	publishingResult = fixed("working.publishing", "The program finished. The receiving PC is still publishing its result files.")
	openingApp       = fixed("working.opening", "Opening the app on the receiving PC.")
	appReady         = fixed("working.ready", "The app is ready for scripts.")

	reviewUnavailable = fixed("issue.review", "The local review agent is unavailable. The receiver will retry.")
	storageProblem    = fixed("issue.storage", "The receiving PC could not copy the inputs to its private working directory. It retries automatically. Its owner can check the free space and file access.")

	programCompleted = fixed("completed.program", "The registered program completed on this computer.")
	appStopped       = fixed("completed.app", "A participant stopped the app session.")

	programMismatch  = fixed("declined.mismatch", "The files do not match this computer's registered program.")
	appMismatch      = fixed("declined.mismatch", "The session does not match this computer's app profile.")
	programWithdrawn = fixed("declined.withdrawn", "The receiving PC removed or changed the registered program or its private location.")
	inputsTooLarge   = fixed("declined.too-large", "The inputs exceed the local service's size limit.")
	inputsNotText    = fixed("declined.not-text", "Text review requires UTF-8 input files.")

	portableTooLarge = fixed("declined.portable-size", "The portable job requires a module up to 32 MiB and an input ZIP up to 64 MiB.")
	zipInvalid       = fixed("declined.zip", "Supply a valid input ZIP with up to 4096 entries.")
	zipTooLarge      = fixed("declined.zip-size", "The input ZIP expands to more than 128 MiB.")
	argsInvalid      = fixed("declined.args", "args.json must contain up to 64 argument strings within 8 KiB.")
	resultTooLarge   = fixed("failed.result-size", "The portable tool exceeded its 64 MiB result limit.")
	portableStorage  = fixed("failed.storage", "The receiving PC could not read or write the portable job's private files.")

	startFailed    = fixed("failed.start", "The receiving PC could not start its configured executable.")
	resultExists   = fixed("failed.exists", "The destination for this job already exists. The worker preserved its contents.")
	resultChanged  = fixed("failed.changed", "The published files no longer match the saved program result. Submit a new request.")
	pngUndecodable = fixed("failed.png", "The PNG image could not be fully decoded.")

	controlsChanged    = fixed("failed.session", "The session's signed request changed unexpectedly.")
	controlsUnreadable = fixed("failed.session", "The receiver could not read the session controls.")

	programTimedOut = fixed("timed-out.program", "The program exceeded its configured time limit.")
	openTimedOut    = fixed("timed-out.open", "The app did not open within the receiving PC's time limit.")
	scriptTimedOut  = fixed("timed-out.script", "The script exceeded the receiving PC's time limit.")

	runInterrupted = fixed("interrupted.program", "This run was interrupted. Submit a new request to run the program again.")
	appInterrupted = fixed("interrupted.app", "The previous app process ended. Open a new session to continue from a saved file.")
	blenderClosed  = fixed("interrupted.app", "Blender closed before the session was stopped.")

	cancelledByRequester = fixed("cancelled.requester", "The requester cancelled this request.")
	cancelledByReceiver  = fixed("cancelled.receiver", "The receiving PC cancelled this request.")
	cancelledBeforeOpen  = fixed("cancelled.requester", "The session was cancelled before the app opened.")

	closedIdle = fixed("closed.idle", "The app session closed after 15 minutes without a script.")
)

func exitedWith(code int) reason {
	return reason{"failed.exit", fmt.Sprintf("The program exited with code %d. The log on the receiving PC has its last output.", code), map[string]string{"code": strconv.Itoa(code)}}
}

func missingOutput(name string) reason {
	return reason{"failed.output", "The program exited without writing its declared result file " + name + ".", map[string]string{"file": name}}
}

func moduleRejected(err error) reason {
	detail := publicAppError(err)
	return reason{"failed.module", "Supply a WASI Preview 1 command module that the receiving PC can start: " + detail, map[string]string{"detail": detail}}
}

func wrongPNGSize(actual, expected ImageSize) reason {
	params := map[string]string{"actual": actual.String(), "expected": expected.String()}
	return reason{"failed.png-size", "The PNG is " + params["actual"] + " instead of the requested " + params["expected"] + ".", params}
}

func inputsVerified(evidence *Evidence) reason {
	files := strconv.Itoa(len(evidence.Inputs))
	why := reason{"completed.verified", "Verified size and SHA-256 for " + files + " input file(s) on the receiving PC.", map[string]string{"files": files}}
	if evidence.PNG != nil {
		why.code, why.params["size"] = "completed.png", evidence.PNG.String()
		why.note += " Decoded the " + why.params["size"] + " PNG."
	}
	return why
}

func (s ImageSize) String() string { return fmt.Sprintf("%d × %d", s.Width, s.Height) }

func appStepReturned(sequence uint64, status string) reason {
	step := strconv.FormatUint(sequence, 10)
	return reason{"working.step", "App step " + step + " returned " + status + ".", map[string]string{"step": step, "result": status}}
}

// asReason ends an app session with the error's own reason if it has one.
func asReason(err error) reason {
	if known, ok := errors.AsType[reason](err); ok {
		return known
	}
	return fixed("failed.app", publicAppError(err))
}

// Reports of version 1.0.13 carry the same fixed notes without a code.
var codeOfNote = func() map[string]string {
	codes := map[string]string{
		"The receiving PC could not create a private working directory. Check its storage and reply to retry.": storageProblem.code,
		"The receiving PC could not copy the input. Check its storage and file access, then reply to retry.":   storageProblem.code,
	}
	for _, r := range []reason{waitingInputs, checkingInputs, preparingProgram, openingApp, appReady, reviewUnavailable, programCompleted, appStopped,
		programMismatch, appMismatch, programWithdrawn, startFailed, resultExists, resultChanged, programTimedOut, scriptTimedOut,
		runInterrupted, appInterrupted, blenderClosed, cancelledBeforeOpen, closedIdle} {
		codes[r.note] = r.code
	}
	return codes
}()

// legacyCode classifies what a service reported before codes existed.
func (r Report) legacyCode() string {
	if code, known := codeOfNote[r.Note]; known || r.Status != "declined" {
		return code
	}
	return "failed.other"
}
