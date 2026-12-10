package plugingo

// WidgetData is rendered by the workspace. Links must target a workspace page.
type WidgetData struct {
	Title string       `json:"title"`
	Count *int64       `json:"count,omitempty"`
	Icon  string       `json:"icon,omitempty"`
	Items []WidgetItem `json:"items,omitempty"`
}

type WidgetItem struct {
	Title string `json:"title"`
	Link  string `json:"link,omitempty"`
	Count *int64 `json:"count,omitempty"`
	Icon  string `json:"icon,omitempty"`
}
