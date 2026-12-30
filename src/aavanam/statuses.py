"""The reason table and the reserved operations (documents 03 and 16). tests/test_kinds.py checks them."""
from __future__ import annotations

REASON_STATUS = {
    'bounds_reached': 'partial',
    'items_not_ok': 'partial',
    'missing_target': 'not_found',
    'unknown_ref': 'not_found',
    'unknown_candidate': 'not_found',
    'unknown_producer_key': 'not_found',  # PRD-OBJ-3
    'producer_removed': 'not_found',  # PRD-OBJ-3
    'not_in_context': 'not_found',
    'payload_missing': 'not_found',
    'removed': 'not_found',  # REL-RMV-7
    'unbound_role': 'unresolved',
    'no_head': 'unresolved',
    'unknown_column': 'unresolved',
    'no_metadata': 'unresolved',
    'missing_value': 'unresolved',  # DAT-MIS-3
    'no_match': 'unresolved',  # BUN-FLT-2
    'multiple_heads': 'ambiguous',
    'overlay_conflict': 'ambiguous',
    'collection_conflict': 'ambiguous',
    'descriptor_profile_mismatch': 'incompatible',
    'runtime_profile_mismatch': 'incompatible',
    'role_schema_mismatch': 'incompatible',
    'schema_mismatch': 'incompatible',
    'value_type': 'incompatible',  # DAT-RNG-7
    'unmatched_dependency': 'incompatible',  # BUN-FLT-2
    'binding_skew': 'incompatible',
    'layer_scope_mismatch': 'incompatible',  # LYR-PRF-3, LYR-OPN-2
    'layer_base_mismatch': 'incompatible',  # LYR-PRF-3, LYR-OPN-2
    'index_stale': 'incompatible',  # the profile aavanam/semantic-index/v1 (IDX-PRF-3)
    'index_query_mismatch': 'incompatible',  # IDX-PRF-3, IDX-SRC-9
    'root_mismatch': 'incompatible',  # the profile aavanam/signed-bundle/v1 (SGN-PRF-2, SGN-KEY-3)
    'key_set_version': 'incompatible',  # SGN-PRF-2, SGN-KEY-6
    'requirement_missing': 'incompatible',  # SGN-PRF-2, SGN-SET-3
    'head_moved': 'incompatible',
    'other_head_moved': 'incompatible',
    'condition_mismatch': 'incompatible',
    'condition_required': 'incompatible',
    'check_outside_snapshot': 'incompatible',
    'receipt_rejected': 'incompatible',
    'activation_required': 'incompatible',
    'activation_mismatch': 'incompatible',
    'lock_has_snapshot': 'incompatible',
    'lock_outside_snapshot': 'incompatible',
    'change_outside_lock': 'incompatible',
    'removal_refused': 'incompatible',
    'producer_key_conflict': 'incompatible',  # PRD-OBJ-2
    'log_moved': 'incompatible',  # PRD-LOG-2
    'unknown_kind': 'unsupported',
    'unsupported_target_kind': 'unsupported',
    'unsupported_operation': 'unsupported',
    'unsupported_profile': 'unsupported',
    'unsupported_selector': 'unsupported',
    'unsupported_budget': 'unsupported',
    'unsupported_dependents': 'unsupported',
    'capability_unavailable': 'unsupported',
    'read_only_store': 'unsupported',
    'read_only_mode': 'unsupported',
    'producer_section_absent': 'unsupported',  # PRD-SEC-1
    'unsupported_role': 'unsupported',  # REL-RMV-1, LIF-GC-1
    'reserved_profile': 'unsupported',
    'malformed_json': 'failed',
    'duplicate_key': 'failed',
    'non_ijson_value': 'failed',
    'unknown_field': 'failed',
    'field_count': 'failed',
    'field_type': 'failed',
    'selector_range': 'failed',
    'excerpt_mismatch': 'failed',
    'payload_form': 'failed',
    'values_form': 'failed',
    'bundle_incomplete': 'failed',
    'statement_required': 'failed',  # the profile aavanam/signed-bundle/v1 (SGN-PRF-2, SGN-IMP-2)
    'trust_root_absent': 'failed',  # SGN-IMP-2, SGN-KEY-6
    'compromised_key': 'failed',  # SGN-IMP-2
    'unknown_key': 'failed',  # SGN-IMP-2
    'signature_invalid': 'failed',  # SGN-IMP-2, SGN-KEY-6
    'statement_mismatch': 'failed',  # SGN-IMP-2
    'unsigned_content': 'failed',  # SGN-IMP-4
    'native_id_conflict': 'failed',
    'section_violation': 'failed',
    'replacement_kind': 'failed',
    'digest_mismatch': 'failed',
    'size_mismatch': 'failed',
    'descriptor_mismatch': 'failed',  # CTX-CHK-1
    'context_expired': 'failed',
    'deadline_exceeded': 'failed',
    'storage_error': 'failed',
    'incomplete_result': 'failed',
    'batch_aborted': 'failed',
}

RESERVED = {  # the profile of each reserved operation (RSV-LST-1)
    'workspace_open': 'aavanam/workspace/v1',
    'workspace_append': 'aavanam/workspace/v1',
    'workspace_read': 'aavanam/workspace/v1',
    'lease_acquire': 'aavanam/lease/v1',
    'lease_release': 'aavanam/lease/v1',
    'open_cross_catalog_context': 'aavanam/cross-catalog/v1',
    'query_build_inputs': 'aavanam/query-build/v1',
    'semantic_search': 'aavanam/semantic-index/v1',
    'declare_signed_collection': 'aavanam/signed-activation/v1',
    'rotate_key_set': 'aavanam/signed-activation/v1',
    'publish_signed': 'aavanam/signed-activation/v1',
    'rotate_root': 'aavanam/signed-activation/v1',
    'mark_compromise': 'aavanam/signed-activation/v1',
    'declare_statement_root': 'aavanam/signed-bundle/v1',  # RSV-LST-6
    'rotate_statement_keys': 'aavanam/signed-bundle/v1',
}

# The order of rule 6 of STS-ENV-3
ORDER = ('failed', 'unsupported', 'incompatible', 'ambiguous', 'unresolved', 'not_found')
