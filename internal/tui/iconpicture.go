package tui

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/EugeneShtoka/kith/internal/config"
	"github.com/EugeneShtoka/kith/internal/filedialog"
)

// A place's icon can be a picture: chosen here, kept by kithd (SavePicture), and named
// in the config by what kithd calls it, so the phone draws it too.

// iconPictureChosenMsg is the file chosen for the icon of group's place.
type iconPictureChosenMsg struct {
	group, path string
	err         error
}

// iconPictureSavedMsg is kithd's name for the picture kept for group's place.
type iconPictureSavedMsg struct {
	group, name string
	err         error
}

// pictureIconRow sets the place's icon to a picture file.
func pictureIconRow(group string) setting {
	return setting{
		key: group + "#picture", group: group, kind: settingOpen, label: "Icon picture",
		show: func(config.Settings) string { return "" },
		open: Model.chooseIconPicture,
	}
}

// chooseIconPicture asks the desktop for the picture, as attaching a file does.
func (m Model) chooseIconPicture() (Model, tea.Cmd) {
	ctx, group := m.ctx, m.choosing.settingGroup
	return m.say("choosing a picture…"), func() tea.Msg {
		path, err := filedialog.File(ctx, "Which picture for its icon?")
		return iconPictureChosenMsg{group: group, path: path, err: err}
	}
}

// handleIconPicture keeps the picture chosen, falling back to a typed path when there is
// no chooser, then sets it as the place's icon.
func (m Model) handleIconPicture(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case iconPictureChosenMsg:
		switch {
		case errors.Is(msg.err, filedialog.ErrCanceled):
			return m.clearStatus(), nil
		case errors.Is(msg.err, filedialog.ErrUnavailable):
			m.choosing.settingGroup = msg.group
			return m.say("no desktop file chooser here — type a path").openPrompt(promptIconPicture), nil
		case msg.err != nil:
			return m.sayErr("file chooser", msg.err), nil
		}
		return m.saveIconPicture(msg.group, msg.path)
	case iconPictureSavedMsg:
		if msg.err != nil {
			return m.sayErr("could not keep the picture", msg.err), nil
		}
		m.choosing.settingGroup = msg.group
		s, ok := m.setting(msg.group + "#icon")
		if !ok {
			return m, nil
		}
		return m.writeSetting(s, msg.name)
	}
	return m, nil
}

// submitIconPicture keeps the picture at a typed path.
func (m Model) submitIconPicture(input string) (Model, tea.Cmd) {
	path, err := expandHome(strings.TrimSpace(input))
	if err != nil || path == "" {
		return m.say("no picture chosen"), nil
	}
	return m.saveIconPicture(m.choosing.settingGroup, path)
}

// saveIconPicture has kithd keep the picture at path, on this machine.
func (m Model) saveIconPicture(group, path string) (Model, tea.Cmd) {
	ctx, backend := m.ctx, m.backend
	return m.doing("keeping the picture…"), func() tea.Msg {
		name, err := backend.SavePicture(ctx, path)
		return iconPictureSavedMsg{group: group, name: name, err: err}
	}
}
