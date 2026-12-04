package com.hackathon.retail.api;

import com.hackathon.retail.config.InputSanitizer;
import com.hackathon.retail.config.RequestTeam;
import com.hackathon.retail.domain.Team;
import com.hackathon.retail.dto.PricingRequest;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.PricingService;
import org.springframework.http.ResponseEntity;
import org.springframework.validation.annotation.Validated;
import org.springframework.web.bind.annotation.*;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.validation.Valid;
import jakarta.validation.constraints.Positive;

@RestController
@Validated
public class PricingController {
    private final PricingService pricingService;
    private final TeamRepository teamRepository;

    public PricingController(PricingService pricingService, TeamRepository teamRepository) {
        this.pricingService = pricingService;
        this.teamRepository = teamRepository;
    }

    @PutMapping("/stores/{id}/pricing")
    public ResponseEntity<?> setPrice(@PathVariable @Positive(message = "store id must be positive") long id,
                                       @Valid @RequestBody PricingRequest req,
                                       HttpServletRequest httpReq) {
        Team team = resolveTeam(httpReq);
        pricingService.setPrice(team, id, req.productCategory(), req.qualityTier(), req.price());
        return ResponseEntity.ok().build();
    }

    private Team resolveTeam(HttpServletRequest req) {
        return RequestTeam.resolve(req, teamRepository);
    }
}
