// Package uikit provides reusable native MyGo controls, visual styles and
// composite layouts. The host owns application state, resource lifetimes and
// business actions. UIKit builds on native interaction and accessibility.
//
// Construct components within a MyGo view. Prefer the signal-based APIs for
// values that can also change outside the control. Pointer adapters are for
// local form drafts; they write changes back through the native callbacks.
// Assign stable keys to dynamic items, and do not retain mounted elements
// beyond their owning view. Colors adapt to the current window theme.
package uikit
