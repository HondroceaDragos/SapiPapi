package com.hackathon.retail.repository;
import com.hackathon.retail.domain.AuctionRound;
import com.hackathon.retail.domain.AuctionRoundStatus;
import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.Team;
import jakarta.persistence.LockModeType;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Lock;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;
import java.util.List;
import java.util.Optional;
public interface AuctionRoundRepository extends JpaRepository<AuctionRound, Long> {
    boolean existsByWinnerTeamId(Long teamId);
    @Query("select distinct r.winnerTeam.id from AuctionRound r where r.winnerTeam is not null")
    List<Long> findWinnerTeamIds();
    @Query("select r from AuctionRound r where r.status = :status "
        + "and (r.game.id = :gameId or (:gameId is null and r.game is null)) and r.store.id in :storeIds order by r.id")
    List<AuctionRound> findScopedRounds(AuctionRoundStatus status, Long gameId, java.util.Collection<Long> storeIds);
    Optional<AuctionRound> findFirstByStatusOrderByIdAsc(AuctionRoundStatus status);
    Optional<AuctionRound> findFirstByGameAndStatusOrderByIdAsc(Game game, AuctionRoundStatus status);
    Optional<AuctionRound> findByIdAndStatus(Long id, AuctionRoundStatus status);
    List<AuctionRound> findByStatus(AuctionRoundStatus status);

    @Lock(LockModeType.PESSIMISTIC_WRITE)
    @Query("""
        select r from AuctionRound r
        where r.id = :roundId and r.status = com.hackathon.retail.domain.AuctionRoundStatus.OPEN
        """)
    Optional<AuctionRound> findOpenByIdForUpdate(@Param("roundId") Long roundId);

    long countByStatus(AuctionRoundStatus status);
    long countByGameAndStatusIn(Game game, List<AuctionRoundStatus> statuses);
    boolean existsByGameAndWinnerTeam(Game game, Team team);
}
