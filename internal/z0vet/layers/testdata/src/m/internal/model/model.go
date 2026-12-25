package model

import (
	"fmt"

	"m/internal/rest" // want `package internal/model \(layer 0\) imports internal/rest \(layer 3\)`
)

var _ = fmt.Sprint(rest.X)
