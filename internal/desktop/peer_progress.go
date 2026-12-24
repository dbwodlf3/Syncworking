package desktop

// UnreceivedChanges counts what the connected devices of a project have not
// received yet, by device. The counts follow from the file lists that the
// devices send each other, so a device that has not sent its list is left out.
func (d *Desktop) UnreceivedChanges(id string) (map[string]int, error) {
	ws := d.lookup(id)
	if ws == nil {
		return map[string]int{}, nil
	}
	return ws.engine.unreceivedChanges()
}

// The requests run without the engine lock, so that the project can stop. An
// engine that is busy sending many files may take its time for them.
func (engine *syncEngine) unreceivedChanges() (map[string]int, error) {
	missing := make(map[string]int)
	engine.mu.Lock()
	session := engine.active
	if session == nil {
		engine.mu.Unlock()
		return missing, nil
	}
	var folders []string
	for _, folder := range session.project.Folders {
		if _, gone := session.unavailable[folder.ID]; !gone {
			folders = append(folders, folder.ID)
		}
	}
	engine.mu.Unlock()
	var links struct{ Connections map[string]connection }
	if err := session.load("system/connections", &links); err != nil {
		return missing, err
	}
	for device, link := range links.Connections {
		if !link.Connected {
			continue
		}
		items, known := 0, true
		for _, folder := range folders {
			var completion struct {
				RemoteState            string
				NeedItems, NeedDeletes int
			}
			if err := session.load("db/completion?folder="+folder+"&device="+device, &completion); err != nil {
				return missing, err
			}
			items += completion.NeedItems + completion.NeedDeletes
			known = known && completion.RemoteState == "valid"
		}
		if known {
			missing[device] = items
		}
	}
	return missing, nil
}
