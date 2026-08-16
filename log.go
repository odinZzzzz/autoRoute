package autoRoute

import "fmt"

func LogDebug(msg string) {
	if !RouteOpt.Debug {
		return
	}
	fmt.Printf("\033[32m[AutoRoute-Debug]:%s \033[0m\r\n", msg)
}

func LogWarn(msg string) {
	fmt.Printf("\033[33m[AutoRoute-Warn]:%s \033[0m\r\n", msg)
}

func LogErr(msg error) {
	fmt.Printf("\033[31m[AutoRoute-Warn]:%s \033[0m\r\n", msg)
}
