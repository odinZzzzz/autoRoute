package main

import (
	"fmt"
	"sync"
	"time"
)

// Task 定义一个通道类型，用于传递任务
type Task struct {
	Data int
}

// worker 定义一个协程处理函数
func worker(id int, taskChan <-chan Task, wg *sync.WaitGroup) {
	defer wg.Done()
	for task := range taskChan {
		fmt.Printf("Worker %d is processing task with data: %d\n", id, task.Data)
		time.Sleep(time.Second)
	}
}

func main() {
	taskChan := make(chan Task, 10)
	var wg sync.WaitGroup

	for i := 1; i <= 3; i++ {
		wg.Add(1)
		go worker(i, taskChan, &wg)
	}

	for i := 1; i <= 10; i++ {
		taskChan <- Task{Data: i}
	}

	close(taskChan)
	wg.Wait()
	fmt.Println("All tasks are processed.")
}
