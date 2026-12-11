package fideo

import (
	"context"
	"os"
	"time"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type model struct {
	// File list, cursor selection, and scroll position (offset is the first
	// visible row; Update keeps it tracking the cursor).
	files  []videoFile
	cursor int
	offset int

	// Terminal size from the last tea.WindowSizeMsg; zero until known, in which
	// case nothing is clipped or truncated.
	width  int
	height int

	// Batch progress.
	processing      bool
	processingCount int // encodes currently in flight
	totalToProcess  int // files queued for this batch
	completedCount  int // files finished successfully (drives the header count)
	done            bool
	userCancelled   bool

	// Overwrite modal state.
	showOverwritePrompt bool
	overwriteCursor     int
	pendingOutputFile   string
	currentIdx          int       // file awaiting the overwrite decision
	promptRaisedAt      time.Time // when the prompt for currentIdx went up (see promptSettle)
	// promptedFile is the entry at pendingOutputFile when the prompt went up
	// (nil if it could not be looked up): the file an Overwrite answer covers.
	promptedFile os.FileInfo

	// Shared components and configuration.
	progressBar  progress.Model
	spinner      spinner.Model
	cancels      map[int]context.CancelFunc
	config       compressionConfig
	videoService *videoService
	// launch starts the worker for a file whose cancel startFile has just
	// registered. nil means processFile; a test sets a fake so the batch handlers
	// can be driven without probing or encoding anything.
	launch func(m model, idx int, ctx context.Context, cancel context.CancelFunc, jobs int) tea.Cmd
	// clock tells the time for promptSettle. nil means time.Now; a test sets one
	// it moves by hand.
	clock func() time.Time
	// look asks the filesystem which output and --overwrite destinations are one
	// file. Its zero value asks the os package; a test counts the lookups.
	look lookup
	err  error
}

func (m model) now() time.Time {
	if m.clock == nil {
		return time.Now()
	}
	return m.clock()
}

type progressMsg struct {
	idx      int
	progress float64
}
type processingStartMsg struct {
	idx int
}

// doneMsg reports a finished file. note, when set, explains an outcome other
// than a fresh output (an --overwrite source kept because re-encoding it did
// not make it smaller).
type doneMsg struct {
	idx  int
	note string
}
type errorMsg struct {
	idx int
	err error
}
type videoInfoMsg struct {
	idx  int
	info string
}
type outputInfoMsg struct {
	idx  int
	info string
}
type autoStartMsg struct{}
type cancelMsg struct{ idx int }

func initialModel(path string) model {
	files := findVideos(path)
	return newModel(files)
}

func newModel(files []videoFile) model {
	p := progress.New(
		progress.WithDefaultGradient(),
		progress.WithoutPercentage(),
	)

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))

	// Pre-select a lone file so enter alone starts it.
	if len(files) == 1 {
		files[0].selected = true
	}

	config := defaultConfig
	return model{
		files:        files,
		progressBar:  p,
		spinner:      sp,
		cancels:      make(map[int]context.CancelFunc),
		config:       config,
		videoService: newVideoService(config),
	}
}

func (m model) Init() tea.Cmd {
	// Auto-start only a lone file the user named on the command line. One found
	// by scanning a directory or matching a pattern waits for enter, so a bare
	// `fideo --overwrite` never replaces a file the user didn't name.
	if len(m.files) == 1 && m.files[0].selected && m.files[0].explicit {
		return func() tea.Msg {
			return autoStartMsg{}
		}
	}
	return nil
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.dispatch(msg)
	// Keep the scroll position tracking the cursor after every message — not
	// only cursor moves: a row grows when its file finishes (In:/Out: lines) or
	// fails, and the terminal can shrink, either of which can push the cursor
	// out of the visible window.
	next.offset = next.scrollOffset()
	return next, cmd
}

// dispatch routes a message to its handler.
func (m model) dispatch(msg tea.Msg) (model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		// Shrink the bar on narrow terminals so a progress line never wraps.
		m.progressBar.Width = max(10, min(40, msg.Width-10))
		return m, nil

	case autoStartMsg:
		cmd := m.startProcessing()
		return m, cmd

	case tea.KeyMsg:
		return m.handleKeyPress(msg)

	case processingStartMsg:
		return m.handleProcessingStart(msg)

	case progressMsg:
		return m.handleProgress(msg)

	case videoInfoMsg:
		return m.handleVideoInfo(msg)

	case outputInfoMsg:
		return m.handleOutputInfo(msg)

	case doneMsg:
		return m.handleDone(msg)

	case errorMsg:
		return m.handleError(msg)

	case cancelMsg:
		return m.handleCancel(msg)

	case spinner.TickMsg:
		if m.processingCount == 0 {
			return m, nil
		}
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd
	}

	return m, nil
}
