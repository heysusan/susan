package domain

// Confirm checks that by may move the item from backlog to ready. It is the only status change that someone makes by hand.
// changeValid is the result of the validation of the change, which the caller runs; on success the caller records the
// confirmation and passes it as Evidence.Confirmed.
func Confirm(item *Item, current Status, by Creator, changeValid bool) error {
	switch {
	case by.Kind != Human:
		return &HumanOnlyError{Kind: by.Kind}
	case current != Backlog:
		return &NotInBacklogError{Status: current}
	case item.Change() == "":
		return &MissingChangeError{ItemID: item.ID()}
	case !changeValid:
		return &InvalidChangeError{Change: item.Change()}
	}
	return nil
}
