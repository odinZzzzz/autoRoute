package autoRoute

// 业务响应统一错误码
const (
	codeOK       = 200
	codeParam    = 401 // 参数解析失败
	codeReject   = 400 // 预处理拦截
	codeNotFound = 404 // 接口不存在
	codeInternal = 500 // 业务方法 panic
	codeBusy     = 886 // 请求队列已满
	codeTimeout  = 888 // 接口超时
)

// errResp 构造统一错误响应
func errResp(code int, msg string) map[string]any {
	return map[string]any{"code": code, "msg": msg}
}
