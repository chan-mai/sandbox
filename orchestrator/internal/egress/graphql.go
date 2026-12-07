package egress

import (
	"errors"
	"fmt"

	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
)

// 過大な文書の解析負荷防止
const maxGraphQLTokens = 100_000

type Operation struct {
	Type string
	Name string
}

// operationName省略時は操作が1つの文書のみ
func SelectOperation(doc, operationName string) (Operation, error) {
	if doc == "" {
		return Operation{}, errors.New("graphql query is empty")
	}
	qd, err := parser.ParseQueryWithTokenLimit(&ast.Source{Input: doc}, maxGraphQLTokens)
	if err != nil {
		return Operation{}, err
	}
	if len(qd.Operations) == 0 {
		return Operation{}, errors.New("no operation in document")
	}
	if operationName == "" {
		if len(qd.Operations) != 1 {
			return Operation{}, errors.New("operationName is required for documents with multiple operations")
		}
		op := qd.Operations[0]
		return Operation{Type: string(op.Operation), Name: op.Name}, nil
	}
	var found *ast.OperationDefinition
	for _, op := range qd.Operations {
		if op.Name == operationName {
			if found != nil {
				return Operation{}, fmt.Errorf("operation %q is defined more than once", operationName)
			}
			found = op
		}
	}
	if found == nil {
		return Operation{}, fmt.Errorf("operation %q not found", operationName)
	}
	return Operation{Type: string(found.Operation), Name: found.Name}, nil
}
