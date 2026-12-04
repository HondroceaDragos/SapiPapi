package com.hackathon.retail.api;

import com.hackathon.retail.config.InputSanitizer;
import com.hackathon.retail.config.ApiKeyFilter;
import com.hackathon.retail.config.RequestTeam;
import com.hackathon.retail.domain.Team;
import com.hackathon.retail.dto.BidRequest;
import com.hackathon.retail.repository.TeamRepository;
import com.hackathon.retail.service.AuctionService;
import org.springframework.http.ResponseEntity;
import org.springframework.validation.annotation.Validated;
import org.springframework.web.bind.annotation.*;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.validation.Valid;

@RestController
@RequestMapping("/auction")
@Validated
public class AuctionController {
    private final AuctionService auctionService;
    private final TeamRepository teamRepository;

    public AuctionController(AuctionService auctionService, TeamRepository teamRepository) {
        this.auctionService = auctionService;
        this.teamRepository = teamRepository;
    }

    @PostMapping("/bid")
    public ResponseEntity<?> placeBid(@Valid @RequestBody BidRequest req, HttpServletRequest httpReq) {
        Team team = resolveTeam(httpReq);
        auctionService.placeBid(team, req.roundId(), req.amount());
        return ResponseEntity.ok().build();
    }

    private Team resolveTeam(HttpServletRequest req) {
        return RequestTeam.resolve(req, teamRepository);
    }
}
