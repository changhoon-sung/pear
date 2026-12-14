package ui

import "github.com/charmbracelet/lipgloss"

// Leave normal transcript text and the screen background to the terminal.
// Reserve the brightest yellow for keys, including in confirmation prompts.
const (
	ColorPear        = lipgloss.Color("#C5E063")
	ColorYellow      = lipgloss.Color("#FFFF00")
	colorText        = lipgloss.Color("#EFF0EB")
	colorMuted       = lipgloss.Color("#A0A6B0")
	colorDescription = lipgloss.Color("#B6BCC5")
	colorPartial     = lipgloss.Color("#B9C2D0")
	colorMic         = lipgloss.Color("#7FD7BA")
	colorSystem      = lipgloss.Color("#76C5FA")
	colorInfo        = lipgloss.Color("#ADEBFC")
	colorWarning     = lipgloss.Color("#F5B972")
	colorAlert       = lipgloss.Color("#FF817A")
	colorDivider     = lipgloss.Color("#596068")
	colorSelection   = lipgloss.Color("#9BBACE")
	colorSelectedInk = lipgloss.Color("#18242C")
)

var (
	TitleStyle    = lipgloss.NewStyle().Foreground(colorText).Bold(true)
	WordmarkStyle = TitleStyle.Foreground(ColorPear)
	HeaderStyle   = lipgloss.NewStyle().Foreground(colorInfo)
	DimStyle      = lipgloss.NewStyle().Foreground(colorMuted)
	DividerStyle  = lipgloss.NewStyle().Foreground(colorDivider)
	SelectedStyle = lipgloss.NewStyle().Foreground(colorSelectedInk).Background(colorSelection).Bold(true)

	// Focus and selected values have different weights in the config grid.
	ConfigFocusStyle  = lipgloss.NewStyle().Foreground(ColorPear).Bold(true)
	ConfigFieldStyle  = DimStyle.Bold(true)
	ConfigValueStyle  = lipgloss.NewStyle().Foreground(colorText)
	ConfigMarkStyle   = lipgloss.NewStyle().Foreground(colorMic)
	ConfigOptionStyle = DimStyle

	PanelTitleStyle       = TitleStyle
	PanelTitleActiveStyle = TitleStyle
	FooterKeyStyle        = lipgloss.NewStyle().Foreground(ColorYellow).Bold(true)
	FooterDescStyle       = lipgloss.NewStyle().Foreground(colorDescription)

	TimestampStyle   = DimStyle
	PartialTextStyle = lipgloss.NewStyle().Foreground(colorPartial).Italic(true)
	DuplicateStyle   = DimStyle.Strikethrough(true)
	MicLabelStyle    = lipgloss.NewStyle().Foreground(colorMic)
	SysLabelStyle    = lipgloss.NewStyle().Foreground(colorSystem)
	LevelPeakStyle   = lipgloss.NewStyle().Foreground(colorWarning)
	LevelEmptyStyle  = DividerStyle
	LiveBadgeStyle   = MicLabelStyle.Bold(true)
	ScrollBadgeStyle = HeaderStyle.Bold(true)

	RecordingDotStyle   = lipgloss.NewStyle().Foreground(colorAlert).Bold(true)
	IdleDotStyle        = DimStyle
	PausedStyle         = HeaderStyle.Bold(true)
	DisconnectedStyle   = DimStyle.Bold(true)
	ModelPreparingStyle = HeaderStyle
	LastSegWarnStyle    = lipgloss.NewStyle().Foreground(colorWarning)
	RecoveringStyle     = LastSegWarnStyle.Bold(true)
	HealMarkerStyle     = LastSegWarnStyle.Italic(true)
	ErrorTextStyle      = lipgloss.NewStyle().Foreground(colorAlert)
	ErrorStyle          = ErrorTextStyle.Bold(true)
	FailedStyle         = ErrorStyle

	FirstLaunchBannerStyle = TitleStyle.
				Border(lipgloss.NormalBorder()).
				BorderForeground(colorInfo).
				Padding(0, 1)

	ErrorModalStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorAlert).
			Padding(0, 1)

	ModelUnavailableBannerStyle = ErrorStyle.
					Border(lipgloss.NormalBorder()).
					BorderForeground(colorAlert).
					Padding(0, 1)
)
