package com.hackathon.retail.api;

import com.hackathon.retail.config.ApiKeyFilter;
import com.hackathon.retail.config.RequestTeam;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.beans.factory.annotation.Autowired;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.SnapshotService;
import com.hackathon.retail.service.SseService;
import org.springframework.http.MediaType;
import org.springframework.web.bind.annotation.*;
import org.springframework.web.servlet.mvc.method.annotation.SseEmitter;

@RestController
public class SseController {
    private final SseService sseService;
    private final SnapshotService snapshotService;
    private final TeamRepository teamRepository;
    private final String adminSecret;
    public static final String ADMIN_STREAM = "__admin__";

    public SseController(SseService streams, SnapshotService snapshots, TeamRepository teams) {
        this(streams, snapshots, teams, "");
    }

    @Autowired
    public SseController(SseService sseService, SnapshotService snapshotService,
                         TeamRepository teamRepository, @Value("${admin.secret}") String adminSecret) {
        this.sseService = sseService;
        this.snapshotService = snapshotService;
        this.teamRepository = teamRepository;
        this.adminSecret = adminSecret;
    }

    @GetMapping(value = "/stream", produces = MediaType.TEXT_EVENT_STREAM_VALUE)
    @com.hackathon.retail.config.GameMutation
    public SseEmitter stream(HttpServletRequest request) {
        if (request.getParameter("apiKey") != null) throw new SecurityException("Stream credentials belong in headers");
        boolean admin = Boolean.TRUE.equals(request.getAttribute(ApiKeyFilter.AUTHENTICATED_ADMIN))
            || adminSecret != null && !adminSecret.isBlank()
                && adminSecret.equals(request.getHeader("X-Admin-Secret"));
        String teamName = admin ? ADMIN_STREAM : RequestTeam.resolveFresh(request, teamRepository).getName();
        SseEmitter emitter = sseService.register(teamName);
        // Immediately bring the just-connected client up to date, so it learns the
        // current phase/leaderboard (and open auction round) regardless of when it
        // connected — including after FINISHED, when no broadcasts are happening.
        try { snapshotService.sendSnapshot(teamName); }
        catch (RuntimeException failure) {
            sseService.unregister(teamName, emitter);
            throw failure;
        }
        return emitter;
    }
}
