package api

// 只给测试用的导出（本文件只在 go test 时编译）。

// PublicRequest 是路由的免鉴权判定（publicRequest），供默认拒绝的路由遍历测试跳过公开路径。
var PublicRequest = publicRequest
