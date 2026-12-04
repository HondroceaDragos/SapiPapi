package com.hackathon.retail.api;

import com.hackathon.retail.config.GameProperties;
import com.hackathon.retail.domain.ContractStatus;
import com.hackathon.retail.domain.Game;
import com.hackathon.retail.config.RequestTeam;
import com.hackathon.retail.repository.SupplierContractRepository;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.GameService;
import jakarta.servlet.http.HttpServletRequest;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.web.bind.annotation.GetMapping;
import org.springframework.web.bind.annotation.RestController;

import java.util.List;

@RestController
public class SupplierLinksController {
    @org.springframework.beans.factory.annotation.Autowired private com.hackathon.retail.service.GameScopeService scope;
    private final SupplierContractRepository contracts;
    private final TeamRepository teams;
    private final GameService gameService;
    private final GameProperties gameDefaults;
    private final String adminSecret;

    public SupplierLinksController(SupplierContractRepository contracts, TeamRepository teams,
                                   GameService gameService, GameProperties gameDefaults,
                                   @Value("${admin.secret}") String adminSecret) {
        this.contracts = contracts;
        this.teams = teams;
        this.gameService = gameService;
        this.gameDefaults = gameDefaults;
        this.adminSecret = adminSecret;
    }

    public record SupplierLink(Long supplierId, Long storeId, String teamName, ContractStatus status) {}

    @GetMapping("/admin/supplier-links")
    @Transactional(readOnly = true)
    public List<SupplierLink> links(HttpServletRequest request) {
        boolean admin = adminSecret != null && !adminSecret.isBlank()
            && adminSecret.equals(request.getHeader("X-Admin-Secret"));
        boolean spectator = false;
        if (!admin) {
            var team = RequestTeam.resolve(request, teams);
            spectator = team != null && "Spectator".equals(team.getName());
            Game g = gameService.findActiveGame().orElse(null);
            boolean visible = g != null ? g.isPlayerSupplierAssociationsVisibility() : gameDefaults.isPlayerSupplierAssociationsVisibility();
            if (team == null || !spectator && !visible)
                throw new SecurityException("Supplier links are not visible to this viewer");
        }
        List<ContractStatus> statuses = admin || spectator
            ? List.of(ContractStatus.ACTIVE, ContractStatus.QUEUED) : List.of(ContractStatus.ACTIVE);
        if (scope != null) return scope.contracts(null, statuses).stream()
            .map(c -> new SupplierLink(c.getSupplier().getId(), c.getStore().getId(), c.getTeam().getName(), c.getStatus()))
            .distinct().toList();
        return contracts.findSupplierStoreLinksByStatusIn(statuses)
            .stream().map(link -> new SupplierLink(link.getSupplierId(), link.getStoreId(),
                link.getTeamName(), link.getStatus())).toList();
    }
}
