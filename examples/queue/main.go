package main

import (
	"fmt"

	"github.com/odinZzzzz/autoRoute/tool"
)

func main() {
	que := tool.GetQueue("game")
	for i := 0; i < 10; i++ {
		que.Enqueue(&tool.ReqData{
			HandlerName: "game",
			MethodName:  fmt.Sprintf("task_%d", i),
		})
	}
	for {
		a, ok := que.Dequeue()
		if !ok {
			break
		}
		fmt.Println(a.MethodName)
	}
}
