module github.com/abrosimov/ergaleia

go 1.27.5

tool google.golang.org/protobuf/cmd/protoc-gen-go

require go.yaml.in/yaml/v3 v3.0.5 // indirect

require (
	github.com/abrosimov/ergaleia-proto v0.2.0
	github.com/stretchr/testify v1.12.1
	google.golang.org/protobuf v1.36.12
)
