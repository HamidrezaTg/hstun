package desktop

import "hstun/mobile"

func startVPN(profileJSON, optionsJSON string) error {
	return mobile.StartVPN(profileJSON, optionsJSON)
}
