package ir_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/maxgfr/feelc/internal/ir"
)

// The first requests of a server look decisions up at the same time, in a model nobody has read yet (the
// merged model of a project). Run with -race.
func TestDecisionConcurrentFirstLookup(t *testing.T) {
	cm := &ir.CompiledModel{}
	for i := range 500 {
		cm.Decisions = append(cm.Decisions, ir.Decision{Name: fmt.Sprint(i)})
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			<-start
			if _, ok := cm.Decision(fmt.Sprint(499 - i)); !ok {
				t.Errorf("decision %d not found", 499-i)
			}
		})
	}
	close(start)
	wg.Wait()
}
