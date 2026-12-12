package pluginapi

// opTable 是全部操作的注册表，各资源文件在 init 中登记。
var opTable = map[string]*OpDef{}

func register(op *OpDef) {
	if _, dup := opTable[op.Name]; dup {
		panic("pluginapi: duplicate op " + op.Name)
	}
	opTable[op.Name] = op
}
