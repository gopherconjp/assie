package discord

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/gopherconjp/assie/internal/app/assistant"
)

const (
	itemPrefix       = "item"
	permissionPrefix = "perm"
	questionPrefix   = "ask"
	pickerPrefix     = "pick"
	menuPrefix       = "menu"
	proposalPrefix   = "member"

	permissionAllow = "allow"
	permissionDeny  = "deny"

	pickerSelect = "select"

	menuPress   = "press"
	menuReflect = "reflect"

	proposalAccept  = "accept"
	proposalDecline = "decline"
)

func joinCustomID(prefix, target, choice string) string {
	return prefix + ":" + target + ":" + choice
}

func parseCustomID(s string) fmt.Stringer {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return nil
	}
	switch parts[0] {
	case itemPrefix:
		return parseItemID(parts[1], parts[2])
	case permissionPrefix:
		return parsePermissionID(parts[1], parts[2])
	case questionPrefix:
		return parseQuestionID(parts[1], parts[2])
	case pickerPrefix:
		if parts[2] == pickerSelect {
			return pickerID{parts[1]}
		}
	case menuPrefix:
		return parseMenuID(parts[1], parts[2])
	case proposalPrefix:
		return parseProposalID(parts[1], parts[2])
	}
	return nil
}

type itemID struct {
	id  int
	act assistant.Action
}

func (c itemID) String() string {
	return joinCustomID(itemPrefix, strconv.Itoa(c.id), string(c.act))
}

func parseItemID(target, choice string) fmt.Stringer {
	id, err := strconv.Atoi(target)
	if err != nil {
		return nil
	}
	act := assistant.Action(choice)
	switch act {
	case assistant.ActionApprove, assistant.ActionReject, assistant.ActionAck, assistant.ActionDismiss:
		return itemID{id, act}
	}
	return nil
}

type permissionID struct {
	key   string
	allow bool
}

func (c permissionID) String() string {
	if c.allow {
		return joinCustomID(permissionPrefix, c.key, permissionAllow)
	}
	return joinCustomID(permissionPrefix, c.key, permissionDeny)
}

func parsePermissionID(target, choice string) fmt.Stringer {
	switch choice {
	case permissionAllow:
		return permissionID{target, true}
	case permissionDeny:
		return permissionID{target, false}
	}
	return nil
}

type questionID struct {
	id, choice int
}

func (c questionID) String() string {
	return joinCustomID(questionPrefix, strconv.Itoa(c.id), strconv.Itoa(c.choice))
}

func parseQuestionID(target, choice string) fmt.Stringer {
	id, err := strconv.Atoi(target)
	if err != nil {
		return nil
	}
	n, err := strconv.Atoi(choice)
	if err != nil {
		return nil
	}
	return questionID{id, n}
}

type pickerID struct {
	key string
}

func (c pickerID) String() string {
	return joinCustomID(pickerPrefix, c.key, pickerSelect)
}

type menuID struct {
	command string
}

func (c menuID) String() string {
	return joinCustomID(menuPrefix, c.command, menuPress)
}

func parseMenuID(command, choice string) fmt.Stringer {
	if choice != menuPress || !slices.ContainsFunc(menuButtons, func(m menuButton) bool { return m.command == command }) {
		return nil
	}
	return menuID{command}
}

type proposalID struct {
	key    string
	accept bool
}

func (c proposalID) String() string {
	if c.accept {
		return joinCustomID(proposalPrefix, c.key, proposalAccept)
	}
	return joinCustomID(proposalPrefix, c.key, proposalDecline)
}

func parseProposalID(target, choice string) fmt.Stringer {
	switch choice {
	case proposalAccept:
		return proposalID{target, true}
	case proposalDecline:
		return proposalID{target, false}
	}
	return nil
}
