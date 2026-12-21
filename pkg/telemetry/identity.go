package telemetry

import (
	"fmt"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func validateSnapshotCardIdentities(cards []Card) error {
	models := make([]model.Card, len(cards))
	for i, card := range cards {
		models[i] = model.Card{
			ID: card.ID, Node: card.Node,
			UUID: card.UUID, PCIAddress: card.PCIAddress,
		}
	}
	if err := model.ValidateCardIdentities(models); err != nil {
		return fmt.Errorf("telemetry: %w", err)
	}
	return nil
}
