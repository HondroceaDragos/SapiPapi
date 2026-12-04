package com.hackathon.retail.repository;
import com.hackathon.retail.domain.ContractStatus;
import com.hackathon.retail.domain.Game;
import com.hackathon.retail.domain.SupplierContract;
import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;
import java.util.List;
import org.springframework.data.domain.Pageable;
public interface SupplierContractRepository extends JpaRepository<SupplierContract, Long> {
    @Query("select distinct c.team.id from SupplierContract c")
    List<Long> findTeamIdsWithContracts();
    @Query("select c from SupplierContract c where (:teamId is null or c.team.id = :teamId) "
        + "and c.status in :statuses and (c.game.id = :gameId or (:gameId is null and c.game is null)) "
        + "and c.store.id in :storeIds and c.supplier.id in :supplierIds and c.team.id in :participantIds order by c.id")
    List<SupplierContract> findScopedContracts(Long teamId, List<ContractStatus> statuses, Long gameId,
        java.util.Collection<Long> storeIds, java.util.Collection<Long> supplierIds, java.util.Collection<Long> participantIds);

    @Query("select c.id as contractId, c.status as status from SupplierContract c "
        + "where c.team.id = :teamId and (c.game.id = :gameId or (:gameId is null and c.game is null)) "
        + "and c.store.id in :storeIds and c.supplier.id in :supplierIds and c.status in ("
        + "com.hackathon.retail.domain.ContractStatus.EXPIRED, com.hackathon.retail.domain.ContractStatus.CANCELLED) order by c.id desc")
    List<TerminalContract> findScopedTerminalContracts(Long teamId, Long gameId, java.util.Collection<Long> storeIds,
        java.util.Collection<Long> supplierIds, Pageable page);
    long countByTeamId(Long teamId);
    long countByTeamIdAndStatusIn(Long teamId, List<ContractStatus> statuses);
    interface SupplierTeam {
        Long getSupplierId();
        String getTeamName();
    }

    @Query("select distinct c.supplier.id as supplierId, c.team.name as teamName "
        + "from SupplierContract c where c.status = :status order by c.supplier.id, c.team.name")
    List<SupplierTeam> findSupplierTeamsByStatus(@Param("status") ContractStatus status);

    interface SupplierStoreLink {
        Long getSupplierId();
        Long getStoreId();
        String getTeamName();
        ContractStatus getStatus();
    }

    @Query("select distinct c.supplier.id as supplierId, c.store.id as storeId, "
        + "c.team.name as teamName, c.status as status from SupplierContract c "
        + "where c.status in :statuses order by c.supplier.id, c.store.id, c.team.name, c.status")
    List<SupplierStoreLink> findSupplierStoreLinksByStatusIn(@Param("statuses") List<ContractStatus> statuses);

    List<SupplierContract> findByStatus(ContractStatus status);
    List<SupplierContract> findByStatusAndGame(ContractStatus status, Game game);
    List<SupplierContract> findByTeamIdAndStatusIn(Long teamId, List<ContractStatus> statuses);
    List<SupplierContract> findByTeamIdAndStatusInAndGame(Long teamId, List<ContractStatus> statuses, Game game);
    List<SupplierContract> findBySupplierIdAndStatus(Long supplierId, ContractStatus status);
    List<SupplierContract> findBySupplierIdAndStatusAndGame(Long supplierId, ContractStatus status, Game game);

    interface TerminalContract {
        Long getContractId();
        ContractStatus getStatus();
    }

    @Query("""
        select c.id as contractId, c.status as status
        from SupplierContract c
        where c.team.id = :teamId
          and c.status in (
              com.hackathon.retail.domain.ContractStatus.EXPIRED,
              com.hackathon.retail.domain.ContractStatus.CANCELLED)
        order by c.id
        """)
    List<TerminalContract> findTerminalContractsByTeamId(@Param("teamId") Long teamId);

    @Query("select c.id as contractId, c.status as status from SupplierContract c "
        + "where c.team.id = :teamId and c.status in ("
        + "com.hackathon.retail.domain.ContractStatus.EXPIRED, "
        + "com.hackathon.retail.domain.ContractStatus.CANCELLED) order by c.id desc")
    List<TerminalContract> findRecentTerminalContracts(@Param("teamId") Long teamId, Pageable page);

    @Query("""
        select c.supplier.id, coalesce(sum(c.quantityPerTick), 0)
        from SupplierContract c
        where c.status = com.hackathon.retail.domain.ContractStatus.QUEUED
        group by c.supplier.id
        """)
    List<Object[]> sumQueuedQuantityBySupplier();

    @Modifying(flushAutomatically = true)
    @Query("""
        update SupplierContract c
        set c.status = com.hackathon.retail.domain.ContractStatus.ACTIVE, c.startTick = :tick
        where c.id = :contractId
          and c.status = com.hackathon.retail.domain.ContractStatus.QUEUED
          and c.endTick > :tick
        """)
    int activateIfQueued(@Param("contractId") Long contractId, @Param("tick") long tick);

    @Modifying(flushAutomatically = true)
    @Query("""
        update SupplierContract c
        set c.status = com.hackathon.retail.domain.ContractStatus.EXPIRED
        where c.id = :contractId
          and c.status = com.hackathon.retail.domain.ContractStatus.QUEUED
          and c.endTick <= :tick
        """)
    int expireQueuedIfDue(@Param("contractId") Long contractId, @Param("tick") long tick);

    @Modifying(flushAutomatically = true)
    @Query("""
        update SupplierContract c
        set c.status = com.hackathon.retail.domain.ContractStatus.EXPIRED
        where c.id = :contractId
          and c.status not in (
              com.hackathon.retail.domain.ContractStatus.QUEUED,
              com.hackathon.retail.domain.ContractStatus.CANCELLED,
              com.hackathon.retail.domain.ContractStatus.EXPIRED)
        """)
    int expireIfActive(@Param("contractId") Long contractId);

    @Modifying(flushAutomatically = true, clearAutomatically = true)
    @Query("""
        update SupplierContract c
        set c.status = com.hackathon.retail.domain.ContractStatus.CANCELLED
        where c.id = :contractId and c.team.id = :teamId
          and c.status not in (
              com.hackathon.retail.domain.ContractStatus.CANCELLED,
              com.hackathon.retail.domain.ContractStatus.EXPIRED)
        """)
    int cancelIfCancellable(@Param("contractId") Long contractId, @Param("teamId") Long teamId);
}
