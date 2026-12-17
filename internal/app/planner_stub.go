package app

import "errors"

// NewPlanner is a stand-in so #39 builds before #38 lands. #38 deletes this
// file and implements NewPlanner for real; #39 deletes it when rebasing.
func (a *App) NewPlanner(be AssistBackend) (Planner, error) {
	return nil, errors.New("the AI planner is not built yet")
}
