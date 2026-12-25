module github.com/pangolin-framework/pangolin/modules/ai/openai

go 1.27.0

toolchain go1.27.4

retract v0.9.0 // Retracted due to invalid character in design document filenames breaking module zip creation; superseded by v0.9.1.

replace github.com/pangolin-framework/pangolin => ../../..

require (
	github.com/openai/openai-go/v4 v4.12.0
	github.com/pangolin-framework/pangolin v0.10.0
)

require (
	github.com/coder/websocket v1.8.15 // indirect
	github.com/tidwall/gjson v1.20.7 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.3.0 // indirect
	github.com/tidwall/sjson v1.2.7 // indirect
)
