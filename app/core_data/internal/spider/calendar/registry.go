package calendar

// registry.go 只保留注册表语义说明：具体实现放在各平台文件里，通过 init() 调用 Register。
//
// 之所以按平台分文件 + init 注册（而不是在 registry.go 里硬编码列表）：
//   - 与 internal/spider 的 Provider 注册范式一致，新增平台只加一个文件；
//   - 单测可以只构造自己的 Fetcher，不依赖全局注册表。
