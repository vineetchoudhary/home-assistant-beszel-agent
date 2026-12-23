package main

import (
	"crypto/sha256"
	"encoding/json"
	"time"
)

// Successful publications live in memory only. Callers validate the current
// Hub response before refreshing anything. Nothing is persisted for replay.
type publishedMessage struct {
	Fingerprint [32]byte
	Payload     string
	At          time.Time
	Retain      bool
}

func (s *service) publicationTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *service) publishMessage(topic, payload string, retain bool, refresh time.Duration, force bool) error {
	return s.publishCompared(topic, payload, payload, retain, refresh, force)
}

func (s *service) publishCompared(topic, payload, comparison string, retain bool, refresh time.Duration, force bool) error {
	now := s.publicationTime()
	fingerprint := sha256.Sum256([]byte(comparison))
	previous, known := s.messages[topic]
	if s.cfg.PublishOnlyChanges && !force && known && previous.Fingerprint == fingerprint && previous.Retain == retain && !now.Before(previous.At) && (refresh <= 0 || now.Sub(previous.At) < refresh) {
		return nil
	}
	if err := s.pub.publish(topic, payload, retain); err != nil {
		return err
	}
	if s.messages == nil {
		s.messages = map[string]publishedMessage{}
	}
	s.messages[topic] = publishedMessage{Fingerprint: fingerprint, Payload: payload, At: now, Retain: retain}
	return nil
}

func (s *service) publishValue(topic, value string, expiry int) error {
	// Fresh, unchanged readings still refresh expire_after. The minimum stale
	// limit of three poll intervals leaves room for the next scheduled poll.
	return s.publishMessage(topic, value, false, publicationRefresh(expiry), false)
}

func publicationRefresh(expiry int) time.Duration {
	// Also populate newly enabled entities without waiting for a long SMART
	// expiry. One minute bounds that delay without retaining live readings.
	if expiry <= 0 {
		return time.Minute
	}
	return min(time.Minute, time.Duration(expiry)*time.Second/2)
}

func (s *service) publishReading(root string, r reading) error {
	attributes, err := json.Marshal(r.Attributes)
	if err != nil {
		return err
	}
	comparison := cloneAttrs(r.Attributes)
	delete(comparison, "source_timestamp")
	if _, primary, grouped := groupedPrimary(r.Family, r.Component); s.cfg.grouped(r.Family) && grouped && primary == r.Key {
		// These describe the source of grouped values. Their actual values are
		// kept in every published snapshot, but alone do not change that snapshot.
		delete(comparison, "attribute_timestamps")
		delete(comparison, "last_updated")
	}
	material, err := json.Marshal(comparison)
	if err != nil {
		return err
	}
	previous, known := s.messages[root]
	changed := !known || previous.Fingerprint != sha256.Sum256([]byte(r.Value))
	previousAttributes, attrsKnown := s.messages[root+"/attributes"]
	if s.cfg.PublishOnlyChanges && !changed && attrsKnown && previousAttributes.Fingerprint == sha256.Sum256(material) {
		// Keep the timestamps of this published data snapshot, rather than
		// creating history rows solely because another identical sample arrived.
		attributes = []byte(previousAttributes.Payload)
	}
	now := s.publicationTime()
	refresh := known && (now.Before(previous.At) || now.Sub(previous.At) >= publicationRefresh(r.Definition.Expiry))
	// A changed value must carry its current source metadata even when all
	// other attributes match. Refreshes include the identical attribute snapshot
	// so newly enabled entities acquire metadata without forcing history changes.
	if err := s.publishCompared(root+"/attributes", string(attributes), string(material), false, 0, changed || refresh); err != nil {
		return err
	}
	return s.publishValue(root, r.Value, r.Definition.Expiry)
}

func (s *service) publishAvailability(root, value string) error {
	if err := s.publishMessage(root+"/availability", value, true, 0, false); err != nil {
		return err
	}
	if value == "offline" {
		// A recovered reading must send a fresh value and attributes before
		// becoming available, even if its value is the same as before the outage.
		delete(s.messages, root)
		delete(s.messages, root+"/attributes")
	}
	return nil
}

func (s *service) resetPublicationCache() {
	s.published = map[string]string{}
	s.messages = nil
}

func (s *service) invalidateReadings() {
	for topic, message := range s.messages {
		if !message.Retain {
			delete(s.messages, topic)
		}
	}
}

// dropEntity removes one entity. The caller writes the manifest once after the
// whole batch, because a write per entity wears flash storage. If that write is
// lost, the next start removes the same entities again.
func (s *service) dropEntity(topic string) error {
	entity := s.state.Topics[topic]
	if err := s.state.clearEntity(s.pub, topic); err != nil {
		return err
	}
	delete(s.published, topic)
	if entity.System != "" {
		root := s.state.hostRoot(entity.System) + "/" + entity.Metric
		delete(s.messages, root)
		delete(s.messages, root+"/attributes")
		delete(s.messages, root+"/availability")
	}
	return nil
}
