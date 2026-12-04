package com.hackathon.retail.api;

import com.hackathon.retail.config.ApiKeyFilter;
import com.hackathon.retail.config.InputSanitizer;
import com.hackathon.retail.config.RequestTeam;
import com.hackathon.retail.domain.Team;
import com.hackathon.retail.dto.ContractRequest;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.ContractService;
import org.springframework.http.ResponseEntity;
import org.springframework.validation.annotation.Validated;
import org.springframework.web.bind.annotation.*;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.validation.Valid;
import jakarta.validation.constraints.Positive;

@RestController
@RequestMapping("/contracts")
@Validated
public class ContractController {
    private final ContractService contractService;
    private final TeamRepository teamRepository;

    public ContractController(ContractService contractService, TeamRepository teamRepository) {
        this.contractService = contractService;
        this.teamRepository = teamRepository;
    }

    @PostMapping
    public ResponseEntity<?> submit(@Valid @RequestBody ContractRequest req, HttpServletRequest httpReq) {
        Team team = resolveTeam(httpReq);
        contractService.submitContract(team, req.supplierId(), req.storeId(),
            req.quantityPerTick(), req.offeredPrice(), req.durationTicks());
        return ResponseEntity.ok().build();
    }

    @DeleteMapping("/{id}")
    public ResponseEntity<?> cancel(@PathVariable @Positive(message = "contract id must be positive") long id, HttpServletRequest httpReq) {
        Team team = resolveTeam(httpReq);
        contractService.cancelContract(team, id);
        return ResponseEntity.ok().build();
    }

    private Team resolveTeam(HttpServletRequest req) {
        return RequestTeam.resolve(req, teamRepository);
    }
}
