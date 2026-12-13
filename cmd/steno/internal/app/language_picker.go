package app

import "strings"

var transcriptionLanguages = []struct{ locale, label string }{
	{"en-US", "English"},
	{"ko-KR", "한국어"},
}

func languageIndex(locale string) int {
	if strings.HasPrefix(strings.ToLower(locale), "ko") {
		return 1
	}
	return 0
}

func languageLabel(locale string) string {
	if locale == "" {
		return "Language: —"
	}
	for _, option := range transcriptionLanguages {
		if strings.HasPrefix(strings.ToLower(locale), option.locale[:2]) {
			return option.label
		}
	}
	return locale
}
