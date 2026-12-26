// Package launchagent defines the exact login entry created and managed by peerfold.
package launchagent

import (
	"encoding/xml"
	"strings"
)

func Plist(exe, component, args string) string {
	var plist strings.Builder
	plist.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>com.peerfold.`)
	xml.EscapeText(&plist, []byte(component))
	plist.WriteString("</string>\n<key>ProgramArguments</key><array>\n")
	for _, arg := range append([]string{exe}, strings.Fields(args)...) {
		plist.WriteString("<string>")
		xml.EscapeText(&plist, []byte(arg))
		plist.WriteString("</string>\n")
	}
	plist.WriteString("</array>\n<key>RunAtLoad</key><true/>\n")
	if component == "resume" {
		plist.WriteString("<key>AbandonProcessGroup</key><true/>\n")
	}
	plist.WriteString("</dict></plist>\n")
	return plist.String()
}
