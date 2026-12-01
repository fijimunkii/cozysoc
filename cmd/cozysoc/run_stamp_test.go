package main

import (
	"testing"
	"time"

	"github.com/fijimunkii/cozysoc/internal/controller/core"
)

func TestRunControlsStampWithTheHandlersController(t *testing.T) {
	elapsed := time.Hour
	controller := core.NewWithClocks("test", 1, time.Second, nil, func() (time.Duration, bool) { return elapsed, true }, time.Now)
	h, err := newControllerAPIHandler(controller, &fakeDeviceStore{}, &fakeDeviceWatchAPIControl{})
	if err != nil {
		t.Fatal(err)
	}
	source := h.runStamp()
	if source == nil {
		t.Fatal("handler offers no stamp source")
	}
	if _, ok := source(); ok {
		t.Fatal("stamp vouched for before measurement began")
	}
	elapsed += time.Second
	controller.RecordTick()
	elapsed += time.Second
	stamp, ok := source()
	if !ok || stamp.Lifetime != controller.Lifetime() || stamp.ElapsedNS != int64(elapsed) || stamp.GapCount != 0 {
		t.Fatalf("stamp %+v %v", stamp, ok)
	}
	if (&controllerAPIHandler{}).runStamp() != nil {
		t.Fatal("a handler without a controller offered a stamp source")
	}
}
