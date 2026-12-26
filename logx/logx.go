// Package logx gates the stdlib logger by level.
package logx

import (
	"log"
	"strings"
	"sync/atomic"
)

type level int32

const (
	levelDebug level = iota
	levelInfo
	levelWarn
)

var current atomic.Int32

func Set(name string) {
	var l level
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "info":
		l = levelInfo
	case "debug":
		l = levelDebug
	default:
		l = levelWarn
	}
	current.Store(int32(l))
}

func Get() string {
	switch level(current.Load()) {
	case levelDebug:
		return "debug"
	case levelInfo:
		return "info"
	}
	return "warn"
}

func enabled(l level) bool { return l >= level(current.Load()) }

func Debugf(format string, a ...any) {
	if enabled(levelDebug) {
		log.Printf("DEBUG "+format, a...)
	}
}

func Infof(format string, a ...any) {
	if enabled(levelInfo) {
		log.Printf("INFO "+format, a...)
	}
}

func Warnf(format string, a ...any)  { log.Printf("WARN "+format, a...) }
func Errorf(format string, a ...any) { log.Printf("ERROR "+format, a...) }
