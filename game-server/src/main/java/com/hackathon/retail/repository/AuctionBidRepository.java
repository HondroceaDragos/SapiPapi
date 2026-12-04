package com.hackathon.retail.repository;
import com.hackathon.retail.domain.AuctionBid;
import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.Team;
import org.springframework.data.jpa.repository.JpaRepository;
import java.util.List;
import java.util.Optional;
public interface AuctionBidRepository extends JpaRepository<AuctionBid, Long> {
    boolean existsByTeamId(Long teamId);
    boolean existsByRound_GameAndTeam(Game game, Team team);
    @org.springframework.data.jpa.repository.Query("select distinct b.team.id from AuctionBid b")
    List<Long> findTeamIdsWithBids();
    List<AuctionBid> findByRoundIdOrderByAmountDescTimestampAsc(Long roundId);
    Optional<AuctionBid> findFirstByRoundIdOrderByAmountDescTimestampAsc(Long roundId);
}
