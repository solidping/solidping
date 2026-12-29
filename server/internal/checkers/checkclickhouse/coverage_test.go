package checkclickhouse

import (
	"testing"

	"github.com/fclairamb/solidping/server/internal/checkers/isolation/isolationtest"
)

var _ = isolationtest.Setup()

func TestMain(m *testing.M) { isolationtest.Main(m) }
