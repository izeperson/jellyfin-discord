package main

import (
	"fmt"
	"sync/atomic"
)

var infoLogLevel atomic.Int32

func init() {
	infoLogLevel.Store(3)
}

func setInfoLogLevel(level int) {
	infoLogLevel.Store(int32(level))
}

func logInfo(msg string, detail string) {
	logInfoAt(3, msg, detail)
}

func logInfoAt(level int, msg string, detail string) {
	if level > int(infoLogLevel.Load()) {
		return
	}
	fmt.Printf("%sINFO-%d%s [%s] %s %s\n", ColorGreen, level, ColorReset, "jellyfin-rpc", msg, detail)
}

func logWarn(msg string, detail string) {
	fmt.Printf("%sWARN%s  [%s] %s %s\n", ColorYellow, ColorReset, "jellyfin-rpc", msg, detail)
}

func logError(msg string, detail string) {
	fmt.Printf("%sERROR%s [%s] %s %s\n", ColorRed, ColorReset, "jellyfin-rpc", msg, detail)
}
