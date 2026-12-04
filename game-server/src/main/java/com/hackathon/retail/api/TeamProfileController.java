package com.hackathon.retail.api;

import com.hackathon.retail.domain.GamePhase;
import com.hackathon.retail.config.GameMutation;
import com.hackathon.retail.config.DisplayNameValidator;
import com.hackathon.retail.config.RequestTeam;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.GameStateService;
import com.hackathon.retail.service.GameRuleException;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.http.ResponseEntity;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.web.bind.annotation.*;
import java.util.Map;

@RestController
public class TeamProfileController {
    private final TeamRepository teams;
    private final GameStateService game;

    public TeamProfileController(TeamRepository teams, GameStateService game) {
        this.teams = teams;
        this.game = game;
    }

    public record DisplayNameRequest(String displayName) {}

    @PutMapping("/teams/me")
    @GameMutation
    @Transactional
    public ResponseEntity<Map<String, Object>> update(@RequestBody DisplayNameRequest body, HttpServletRequest request) {
        var team = RequestTeam.resolveFresh(request, teams);
        if (game.getPhase() != GamePhase.LOBBY)
            throw new IllegalStateException("Display names can only be changed in the lobby");
        String name = DisplayNameValidator.validate(body.displayName());
        String nameKey = DisplayNameValidator.comparisonKey(name);
        // GameMutation holds the single-server game lock through this transaction's commit,
        // so two simultaneous requests cannot both claim the same available display name.
        boolean taken = teams.findAll().stream()
            .filter(other -> !other.getName().equals(team.getName()))
            .anyMatch(other -> nameKey.equals(DisplayNameValidator.comparisonKey(other.getDisplayName()))
                || nameKey.equals(DisplayNameValidator.comparisonKey(other.getName())));
        if (taken) throw GameRuleException.conflict("DISPLAY_NAME_TAKEN",
            "Display name is already used or reserved by another team");
        team.setDisplayName(name);
        teams.save(team);
        return ResponseEntity.ok(Map.of("teamName", team.getName(), "displayName", team.getDisplayName(), "balance", team.getBalance()));
    }
}
