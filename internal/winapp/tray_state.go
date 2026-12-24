package winapp

// TrayState controls which Starline HiDPI system-tray icon variant is displayed.
type TrayState uint8

const (
	// TrayStateOffline renders the muted cool-slate Starline mark (kernel stopped).
	TrayStateOffline TrayState = iota
	// TrayStateOnline renders the luminous starlight-blue mark with emerald satellite dot.
	TrayStateOnline
	// TrayStateWarn renders the warm amber Starline mark (degraded/error/recovery needed).
	TrayStateWarn
)
