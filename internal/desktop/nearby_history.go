package desktop

import (
	"cmp"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

const (
	nameMemory      = 90 * 24 * time.Hour
	maxKnownDevices = 256
)

var errNearbyHistory = errors.New("주변 기기 이름 기록을 저장할 수 없습니다.")

// knownDevice lets a PC that takes over the name of another one stand out, even
// while the other one is offline.
type knownDevice struct {
	Name      string
	Seen      time.Time // The day of its last announcement.
	Confirmed bool      `json:",omitempty"` // A person knows that this device uses the name.
}

// loadHistory starts empty when the file is damaged. Discovery needs only the
// key and the name of this PC.
func (d *nearbyDiscovery) loadHistory() {
	data, err := os.ReadFile(d.historyPath)
	if err == nil {
		err = json.Unmarshal(data, &d.known)
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("nearby device history: %v", err)
	}
	if err != nil || d.known == nil {
		d.known = make(map[string]knownDevice)
	}
}

// saveHistory writes outside d.mu, which every status request needs.
func (d *nearbyDiscovery) saveHistory(now time.Time) error {
	d.saving.Lock()
	defer d.saving.Unlock()
	d.mu.Lock()
	if !d.unsaved {
		defer d.mu.Unlock()
		return d.saveErr
	}
	d.forgetNames(now)
	if excess := len(d.known) - maxKnownDevices; excess > 0 {
		oldest := slices.SortedFunc(maps.Keys(d.known), func(a, b string) int {
			first, second := d.known[a], d.known[b]
			if first.Confirmed != second.Confirmed {
				if second.Confirmed {
					return -1
				}
				return 1
			}
			return cmp.Or(first.Seen.Compare(second.Seen), cmp.Compare(a, b))
		})
		for _, id := range oldest[:excess] {
			delete(d.known, id)
		}
	}
	known := maps.Clone(d.known)
	d.unsaved = false
	d.mu.Unlock()
	err := atomicfile.WriteJSON(d.historyPath, known)
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil {
		d.saveErr = nil
		return nil
	}
	if d.saveErr == nil {
		log.Printf("saving the nearby device history: %v", err)
	}
	d.unsaved, d.saveErr = true, errNearbyHistory
	return d.saveErr
}

// forgetNames drops the devices that nobody has confirmed or seen for long. Call
// with d.mu held.
func (d *nearbyDiscovery) forgetNames(now time.Time) {
	maps.DeleteFunc(d.known, func(_ string, device knownDevice) bool {
		return !device.Confirmed && now.Sub(device.Seen) > nameMemory
	})
}

// remember notes the name of a device. New ones never push out those that are
// known already. Call with d.mu held.
func (d *nearbyDiscovery) remember(id, name string, now time.Time) {
	device, known := d.known[id]
	if !known && len(d.known) >= maxKnownDevices {
		d.forgetNames(now)
	}
	today := now.UTC().Truncate(24 * time.Hour)
	if device.Name == name && !today.After(device.Seen) || !known && len(d.known) >= maxKnownDevices {
		return
	}
	device.Confirmed = device.Confirmed && device.Name == name
	device.Name, device.Seen = name, today
	d.known[id] = device
	d.unsaved = true
}

// foldName keeps only what people can tell apart.
func foldName(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return unicode.ToLower(r)
	}, name)
}

func (d *nearbyDiscovery) nameConflict(id, name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sharesName(id, name, d.usedNames(time.Now()))
}

// usedNames returns up to two devices for each name that is or was in use, this
// PC included. The memory can be too full to hold all that are online. Call with
// d.mu held.
func (d *nearbyDiscovery) usedNames(now time.Time) map[string][]string {
	names := map[string][]string{foldName(d.self.Name): {d.self.ID}}
	add := func(id, name string) {
		name = foldName(name)
		if ids := names[name]; len(ids) < 2 && !slices.Contains(ids, id) {
			names[name] = append(ids, id)
		}
	}
	for id, device := range d.known {
		if now.Sub(device.Seen) < nameMemory {
			add(id, device.Name)
		}
	}
	for id, peer := range d.online {
		if now.Before(peer.expires) {
			add(id, peer.name)
		}
	}
	return names
}

// sharesName reports whether usedNames has another device with this name and
// nobody has confirmed this one. Call with d.mu held.
func (d *nearbyDiscovery) sharesName(id, name string, names map[string][]string) bool {
	if device := d.known[id]; device.Confirmed && device.Name == name {
		return false
	}
	return slices.ContainsFunc(names[foldName(name)], func(other string) bool { return other != id })
}

// ConfirmNearbyDevice records that a device may use its present name although
// another one used it too.
func (d *Desktop) ConfirmNearbyDevice(id string) error {
	if d.nearby == nil {
		return errors.New("주변 기기 설정을 사용할 수 없습니다")
	}
	return d.nearby.confirm(id, time.Now())
}

func (d *nearbyDiscovery) confirm(id string, now time.Time) error {
	d.mu.Lock()
	device, known := d.known[id]
	if peer := d.online[id]; !known && now.Before(peer.expires) {
		device, known = knownDevice{Name: peer.name, Seen: now.UTC().Truncate(24 * time.Hour)}, true // The memory was full.
	}
	if known {
		device.Confirmed = true
		d.known[id], d.unsaved = device, true
	}
	d.mu.Unlock()
	if !known {
		return errors.New("이 기기를 주변에서 다시 찾은 뒤 확인하세요")
	}
	return d.saveHistory(now)
}
