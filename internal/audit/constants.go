package audit

const (
	missingRootsErrorMessageConstant            = "no repository roots provided; specify --roots or configure defaults"
	normalizeRepositoryPathErrorMessageConstant = "failed to normalize repository path"
	debugDiscoveredTemplate                     = "DEBUG: discovered %d candidate repos under: %s\n"
	debugCheckingTemplate                       = "DEBUG: checking %s\n"
	csvHeaderFinalRepository                    = "final_github_repo"
	csvHeaderFolderName                         = "folder_name"
	csvHeaderOriginRemoteStatus                 = "origin_remote_status"
	csvHeaderNameMatches                        = "name_matches"
	csvHeaderRemoteDefault                      = "remote_default_branch"
	csvHeaderLocalBranch                        = "local_branch"
	csvHeaderInSync                             = "in_sync"
	csvHeaderRemoteProtocol                     = "remote_protocol"
	csvHeaderOriginCanonical                    = "origin_matches_canonical"
	csvHeaderWorktreeDirty                      = "worktree_dirty"
	csvHeaderDirtyFiles                         = "dirty_files"
	gitIsInsideWorkTreeFlagConstant             = "--is-inside-work-tree"
	gitTrueOutputConstant                       = "true"
)
