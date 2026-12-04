package com.hackathon.retail.dto;

/** Roster metadata deliberately excludes credentials. */
public record TeamSummaryResponse(Long id, String name, String displayName, boolean spectator,
                                  boolean active, boolean connected, boolean deletable, String deletionReason) {}
