package graphql

import (
	"slices"
	"strings"

	"platrium/internal/workspace"
)

func mapWorkspaceChoice(c *workspace.Choice) *FileWorkspaceApp {
	return &FileWorkspaceApp{ID: c.App.ID, Name: c.App.Name, CanEdit: c.Edit}
}

// mapWorkspaceApp takes what the calls that change an app return.
func mapWorkspaceApp(a *workspace.App, err error) (*WorkspaceApp, error) {
	if err != nil {
		return nil, err
	}
	canEdit := map[string]bool{}
	for _, t := range a.FileTypes {
		canEdit[t.Extension] = canEdit[t.Extension] || t.Edit
	}
	types := make([]*WorkspaceFileType, 0, len(canEdit))
	for ext, edit := range canEdit {
		types = append(types, &WorkspaceFileType{Extension: ext, CanEdit: edit})
	}
	slices.SortFunc(types, func(x, y *WorkspaceFileType) int { return strings.Compare(x.Extension, y.Extension) })
	return &WorkspaceApp{
		ID: a.ID, Name: a.Name, Protocol: WorkspaceProtocol(a.Protocol), URL: a.URL, Enabled: a.Enabled,
		FileTypes: types, FileTypesReadAt: a.FileTypesReadAt,
	}, nil
}

func toWorkspaceAppInput(in WorkspaceAppInput) workspace.AppInput {
	return workspace.AppInput{Name: in.Name, URL: in.URL, Protocol: workspace.Protocol(in.Protocol)}
}
