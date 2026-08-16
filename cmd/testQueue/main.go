package main

import (
	"fmt"
	"github.com/odinZzzzz/autoRoute/tool"
)

func main() {
	var que = tool.GetQueue("game")
	for i := 0; i < 10; i++ {
		que.Enqueue(&tool.ReqData{
			HandlerName: "game",
			MethodName:  fmt.Sprintf("task_%d", i),
		})
	}
	for {
		a, b := que.Dequeue()
		if !b {
			break
		}
		fmt.Println(a.MethodName)
	}
}
