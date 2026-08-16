package main

import (
	"fmt"
	"reflect"

	"github.com/odinZzzzz/autoRoute/tool"
)

func main() {
	myFunc := func(a int, b string) bool {
		fmt.Printf("a = %d, b = %s\n", a, b)
		return true
	}

	funcType := reflect.TypeOf(myFunc)
	metadata := tool.FunctionMetadata{
		Name:       "myFunc",
		ParamTypes: []string{funcType.In(0).String(), funcType.In(1).String()},
		ReturnType: funcType.Out(0).String(),
	}

	if err := tool.ExportFunctionMetadata("func_metadata.bin", metadata); err != nil {
		fmt.Println("Error exporting function metadata:", err)
	}

	importedMetadata, err := tool.ImportFunctionMetadata("func_metadata.bin")
	if err != nil {
		fmt.Println("Error importing function metadata:", err)
	} else {
		fmt.Printf("Imported Function Metadata: %+v\n", importedMetadata)
	}
}
