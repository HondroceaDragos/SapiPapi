package com.hackathon.retail.repository;
import com.hackathon.retail.domain.Team;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;
import java.util.Optional;
public interface TeamRepository extends JpaRepository<Team, Long> {
    Optional<Team> findByApiKeyHash(String apiKeyHash);
    default Optional<Team> findByApiKey(String apiKey) {
        return apiKey == null ? Optional.empty() : findByApiKeyHash(
                com.hackathon.retail.config.ApiKeyHasher.hash(apiKey));
    }
    long countByActiveTrueAndNameNot(String name);

    // A scalar read avoids returning an entity made stale by an earlier bulk debit.
    @Query("select t.balance from Team t where t.id = :teamId")
    Optional<Long> findBalanceById(@Param("teamId") Long teamId);

    @Modifying(flushAutomatically = true)
    @Query("update Team t set t.balance = t.balance - :cost "
        + "where t.id = :teamId and t.balance >= :cost")
    int debitIfAffordable(@Param("teamId") Long teamId, @Param("cost") long cost);

    @Modifying(flushAutomatically = true)
    @Query("update Team t set t.balance = t.balance + :amount where t.id = :teamId")
    int adjustBalance(@Param("teamId") Long teamId, @Param("amount") long amount);

    @Modifying(flushAutomatically = true)
    @Query("update Team t set t.balance = t.balance + :revenue, "
        + "t.totalRevenue = t.totalRevenue + :revenue where t.id = :teamId")
    int addRevenue(@Param("teamId") Long teamId, @Param("revenue") long revenue);
}
