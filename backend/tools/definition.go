package tools

// 内置工具的 OpenAI function schema 骨架：各工具的 Definition 只有名称、
// 描述、参数表三处不同，外层构造逐字相同。收敛到这里避免 15 份复制粘贴；
// 序列化结果由 definition_golden_test.go 逐字节锁住，改这里先跑那个测试。

import (
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/shared"
)

func functionTool(name, description string, params shared.FunctionParameters) openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name:        name,
		Description: openai.String(description),
		Parameters:  params,
	})
}
