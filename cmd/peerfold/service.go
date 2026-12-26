package main

import "github.com/ispengya/peerfold/internal/service"

var (
	pidFilePath      = service.PIDPath
	writePID         = service.WritePID
	readPID          = service.ReadPID
	clearPID         = service.ClearPID
	killProcess      = service.Stop
	launchBackground = service.LaunchBackground
	isProcessAlive   = service.IsProcessAlive
	setAutoStart     = service.SetAutoStart
	removeAutoStart  = service.RemoveAutoStart
	hasAutoStart     = service.HasAutoStart
)
