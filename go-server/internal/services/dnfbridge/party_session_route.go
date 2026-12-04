package dnfbridge

// A dungeon request may arrive on a registered auxiliary socket. Directory
// ownership and transport ownership are separate immutable bindings; neither
// can be renewed when an old loading callback is retried.
type partySessionRoute struct {
	canonical, transport                           boundGameSessionCharacter
	canonicalAccount, transportAccount             string
	canonicalAuthenticated, transportAuthenticated bool
	connID                                         string
	authorized                                     bool
}

func (s *Service) snapshotPartySessionRoute(transport *gameSession) partySessionRoute {
	s.mu.Lock()
	defer s.mu.Unlock()
	if transport == nil {
		return partySessionRoute{}
	}
	id := transport.selectedCharacterID
	canonical := s.gameSessions[id]
	if id == 0 || canonical == nil || canonical.selectedCharacterID != id {
		return partySessionRoute{}
	}
	route := partySessionRoute{
		canonical:        boundGameSessionCharacter{session: canonical, character: id, generation: canonical.characterGeneration},
		transport:        boundGameSessionCharacter{session: transport, character: id, generation: transport.characterGeneration},
		canonicalAccount: canonical.accountID, transportAccount: transport.accountID,
		canonicalAuthenticated: canonical.accountFromToken, transportAuthenticated: transport.accountFromToken,
		connID: transport.connID,
	}
	account := s.accountIDForSession(&gameSession{accountID: route.transportAccount, accountFromToken: route.transportAuthenticated})
	canonicalAccount := s.accountIDForSession(&gameSession{accountID: route.canonicalAccount, accountFromToken: route.canonicalAuthenticated})
	route.authorized = canonical == transport || account != "" && account == canonicalAccount
	return route
}

func (s *Service) partySessionRouteCurrent(route partySessionRoute) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.partySessionRouteCurrentLocked(route)
}

// Caller holds s.mu, including the atomic loading-admission claim.
func (s *Service) partySessionRouteCurrentLocked(route partySessionRoute) bool {
	c, t := route.canonical, route.transport
	return route.authorized && c.session != nil && t.session != nil && c.character != 0 && c.character == t.character &&
		s.gameSessions[c.character] == c.session && c.session.selectedCharacterID == c.character && c.session.characterGeneration == c.generation &&
		t.session.selectedCharacterID == t.character && t.session.characterGeneration == t.generation &&
		c.session.accountID == route.canonicalAccount && c.session.accountFromToken == route.canonicalAuthenticated &&
		t.session.accountID == route.transportAccount && t.session.accountFromToken == route.transportAuthenticated &&
		(c.session == t.session || route.connID != "" && t.session.connID == route.connID && s.liveGameSessions[route.connID] == t.session)
}
