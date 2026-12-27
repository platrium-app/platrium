//go:build ee

package main

import (
	"platrium/internal/app"
	"platrium/internal/ee/auditlog"
)

// extend returns what the edition adds to every process.
func extend(a *app.App) app.Extension { return auditlog.New(a).Extension() }
