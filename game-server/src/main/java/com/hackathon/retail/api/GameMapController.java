package com.hackathon.retail.api;

import com.hackathon.retail.config.RequestTeam;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.GameScopeService;
import com.hackathon.retail.service.MapUploadService;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.http.CacheControl;
import org.springframework.http.ResponseEntity;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

import java.io.IOException;
import java.util.LinkedHashMap;
import java.util.Map;

@RestController
public class GameMapController {
    private final GameScopeService scope;
    private final MapUploadService maps;
    private final TeamRepository teams;
    private final String adminSecret;

    public GameMapController(GameScopeService scope, MapUploadService maps, TeamRepository teams,
            @Value("${admin.secret}") String adminSecret) {
        this.scope = scope; this.maps = maps; this.teams = teams; this.adminSecret = adminSecret;
    }

    @GetMapping("/game/map")
    public ResponseEntity<Map<String, Object>> getMap(HttpServletRequest request) throws IOException {
        if (adminSecret == null || adminSecret.isBlank() || !adminSecret.equals(request.getHeader("X-Admin-Secret")))
            RequestTeam.resolve(request, teams);
        Long mapId = scope.current().mapId();
        Map<String, Object> result = new LinkedHashMap<>();
        result.put("mapId", mapId);
        result.put("data", mapId == null ? null : maps.getRendererData(mapId));
        return ResponseEntity.ok().cacheControl(CacheControl.noStore()).body(result);
    }
}
