package errcode

// Code 是后端错误的稳定标识，前端按 Code 本地化，不依赖中文文案匹配。
// 本文件中的错误码与中英文模板为单一事实来源，新增错误时在此登记并由 errcode.New/Errorf 引用。
const (
	ErrACronJobIsRunningCannotImportABackupNow                                                                        Code = "a_cron_job_is_running_cannot_import_a_backup_now"
	ErrACronJobIsRunningCannotSwitchWorkspaceNow                                                                      Code = "a_cron_job_is_running_cannot_switch_workspace_now"
	ErrAQueuedMessageIsAlreadyWaitingToBeSent                                                                         Code = "a_queued_message_is_already_waiting_to_be_sent"
	ErrASkillWithTheSameNameAlreadyExists                                                                             Code = "a_skill_with_the_same_name_already_exists"
	ErrATurnIsRunningCannotSwitchWorkspaceNow                                                                         Code = "a_turn_is_running_cannot_switch_workspace_now"
	ErrATurnIsRunningWaitForItToFinishBeforeImportingABackup                                                          Code = "a_turn_is_running_wait_for_it_to_finish_before_importing_a_backup"
	ErrATurnOrCronJobIsRunningCannotSwitchWorkspaceNow                                                                Code = "a_turn_or_cron_job_is_running_cannot_switch_workspace_now"
	ErrAccountIsRequired                                                                                              Code = "account_is_required"
	ErrAddressContainsAnIllegalNewline                                                                                Code = "address_contains_an_illegal_newline"
	ErrAgentIsNotInitialized                                                                                          Code = "agent_is_not_initialized"
	ErrApiResponseExceedsTheSizeLimit                                                                                 Code = "api_response_exceeds_the_size_limit"
	ErrApiStreamingResponseExceedsTheSizeLimit                                                                        Code = "api_streaming_response_exceeds_the_size_limit"
	ErrApprovalTargetIsRequired                                                                                       Code = "approval_target_is_required"
	ErrArchiveContainsAnIllegalPath                                                                                   Code = "archive_contains_an_illegal_path"
	ErrArchiveContainsMultipleTopLevelEntriesOrLooseFilesOnlyASingleSkillCanBeImported                                Code = "archive_contains_multiple_top_level_entries_or_loose_files_only_a_single_skill_can_be_imported"
	ErrArchiveDoesNotContainSkillMd                                                                                   Code = "archive_does_not_contain_skill_md"
	ErrArchiveFileCountExceedsLimit                                                                                   Code = "archive_file_count_exceeds_limit"
	ErrArchiveIsEmpty                                                                                                 Code = "archive_is_empty"
	ErrArgumentsAreNotAValidJsonObject                                                                                Code = "arguments_are_not_a_valid_json_object"
	ErrArgumentsMustBeAJsonObjectNotNull                                                                              Code = "arguments_must_be_a_json_object_not_null"
	ErrAskUserAtMostOptions                                                                                           Code = "ask_user_at_most_options"
	ErrAskUserDuplicateOption                                                                                         Code = "ask_user_duplicate_option"
	ErrAskUserOptionExceedsCharacters                                                                                 Code = "ask_user_option_exceeds_characters"
	ErrAskUserOptionsCannotBeEmpty                                                                                    Code = "ask_user_options_cannot_be_empty"
	ErrAskUserQuestionCannotExceedCharacters                                                                          Code = "ask_user_question_cannot_exceed_characters"
	ErrAskUserQuestionIsRequired                                                                                      Code = "ask_user_question_is_required"
	ErrAtMostImageAttachments                                                                                         Code = "at_most_image_attachments"
	ErrBackupConfigIsNotValidJson                                                                                     Code = "backup_config_is_not_valid_json"
	ErrBackupContainsAnIllegalPath                                                                                    Code = "backup_contains_an_illegal_path"
	ErrBackupFileCountExceedsLimit                                                                                    Code = "backup_file_count_exceeds_limit"
	ErrBackupTotalSizeExceedsTheLimit                                                                                 Code = "backup_total_size_exceeds_the_limit"
	ErrBuiltInSkillCannotBeDeleted                                                                                    Code = "built_in_skill_cannot_be_deleted"
	ErrBuiltInSkillCannotBeEdited                                                                                     Code = "built_in_skill_cannot_be_edited"
	ErrBuiltInSkillDirectoryDoesNotMatchFrontmatterName                                                               Code = "built_in_skill_directory_does_not_match_frontmatter_name"
	ErrBuiltInSkillHasAnInvalidSkillMd                                                                                Code = "built_in_skill_has_an_invalid_skill_md"
	ErrBuiltInSkillIsMissingSkillMd                                                                                   Code = "built_in_skill_is_missing_skill_md"
	ErrCannotAccessDirectory                                                                                          Code = "cannot_access_directory"
	ErrCannotOpenABrowserForOauthAuthorizationOfMcpServerOpeningLinksIsNotSupportedHere                               Code = "cannot_open_a_browser_for_oauth_authorization_of_mcp_server_opening_links_is_not_supported_here"
	ErrCannotParseTimeUse202611252200OrRfc3339                                                                        Code = "cannot_parse_time_use_2026_11_25_22_00_or_rfc3339"
	ErrCommandContentExceedsMbLimit                                                                                   Code = "command_content_exceeds_mb_limit"
	ErrCommandDirectoryIsNotInitialized                                                                               Code = "command_directory_is_not_initialized"
	ErrCommandDoesNotExist                                                                                            Code = "command_does_not_exist"
	ErrCommandFilesMustStartWithYamlFrontmatter                                                                       Code = "command_files_must_start_with_yaml_frontmatter"
	ErrCommandIsRequired                                                                                              Code = "command_is_required"
	ErrCommandNameIsInvalid                                                                                           Code = "command_name_is_invalid"
	ErrCompatibilityCannotExceed500Characters                                                                         Code = "compatibility_cannot_exceed_500_characters"
	ErrConfigFileTopLevelMustBeAJsonObject                                                                            Code = "config_file_top_level_must_be_a_json_object"
	ErrConfigurationFailedToLoadWritesAreBlocked                                                                      Code = "configuration_failed_to_load_writes_are_blocked"
	ErrConfigurationIsNotInitialized                                                                                  Code = "configuration_is_not_initialized"
	ErrCronDefinitionsAreNotAValidJsonArray                                                                           Code = "cron_definitions_are_not_a_valid_json_array"
	ErrCronDefinitionsInTheBackupAreInvalidNothingWasImported                                                         Code = "cron_definitions_in_the_backup_are_invalid_nothing_was_imported"
	ErrCronSchedulerIsNotInitialized                                                                                  Code = "cron_scheduler_is_not_initialized"
	ErrCurrentModelIsNotInTheList                                                                                     Code = "current_model_is_not_in_the_list"
	ErrDefaultApprovalModeIsRequired                                                                                  Code = "default_approval_mode_is_required"
	ErrDefaultSubagentModelDoesNotExistOrIsDisabled                                                                   Code = "default_subagent_model_does_not_exist_or_is_disabled"
	ErrDescriptionMustBe11024Characters                                                                               Code = "description_must_be_1_1024_characters"
	ErrDirectoryIsNotAMarketplaceMissing                                                                              Code = "directory_is_not_a_marketplace_missing"
	ErrDownloadDestinationPathIsEmpty                                                                                 Code = "download_destination_path_is_empty"
	ErrDownloadFailed                                                                                                 Code = "download_failed"
	ErrDownloadReturnedStatus                                                                                         Code = "download_returned_status"
	ErrDownloadUrlIsEmpty                                                                                             Code = "download_url_is_empty"
	ErrDownloadedFileExceedsBytes                                                                                     Code = "downloaded_file_exceeds_bytes"
	ErrDuplicateModelName                                                                                             Code = "duplicate_model_name"
	ErrDuplicateTaskId                                                                                                Code = "duplicate_task_id"
	ErrEnvironmentVariableMustBeKeyValueGot                                                                           Code = "environment_variable_must_be_key_value_got"
	ErrExceedsSingleFileOrTotalSizeLimit                                                                              Code = "exceeds_single_file_or_total_size_limit"
	ErrExecutionTimeMustBeLaterThanNow                                                                                Code = "execution_time_must_be_later_than_now"
	ErrExternalSkillNameIsRequired                                                                                    Code = "external_skill_name_is_required"
	ErrExtractedSizeExceedsLimitMb                                                                                    Code = "extracted_size_exceeds_limit_mb"
	ErrFailed                                                                                                         Code = "failed"
	ErrFailedToBackUpOldDirectory                                                                                     Code = "failed_to_back_up_old_directory"
	ErrFailedToBuildAnthropicMessage                                                                                  Code = "failed_to_build_anthropic_message"
	ErrFailedToBuildDownloadRequest                                                                                   Code = "failed_to_build_download_request"
	ErrFailedToBuildResponsesInput                                                                                    Code = "failed_to_build_responses_input"
	ErrFailedToBuildUpdateCheckRequest                                                                                Code = "failed_to_build_update_check_request"
	ErrFailedToCheckMemoryFile                                                                                        Code = "failed_to_check_memory_file"
	ErrFailedToCheckPersonaFile                                                                                       Code = "failed_to_check_persona_file"
	ErrFailedToCleanNewDirectory                                                                                      Code = "failed_to_clean_new_directory"
	ErrFailedToCleanOldBuiltInSkill                                                                                   Code = "failed_to_clean_old_built_in_skill"
	ErrFailedToCloneGitRepository                                                                                     Code = "failed_to_clone_git_repository"
	ErrFailedToCloseDownloadedFile                                                                                    Code = "failed_to_close_downloaded_file"
	ErrFailedToConnectToPublicAddressOf                                                                               Code = "failed_to_connect_to_public_address_of"
	ErrFailedToConnectToSmtpServer                                                                                    Code = "failed_to_connect_to_smtp_server"
	ErrFailedToCopyPluginFiles                                                                                        Code = "failed_to_copy_plugin_files"
	ErrFailedToCreateArchive                                                                                          Code = "failed_to_create_archive"
	ErrFailedToCreateBackupDirectory                                                                                  Code = "failed_to_create_backup_directory"
	ErrFailedToCreateBackupFile                                                                                       Code = "failed_to_create_backup_file"
	ErrFailedToCreateDownloadDirectory                                                                                Code = "failed_to_create_download_directory"
	ErrFailedToCreateDownloadTempFile                                                                                 Code = "failed_to_create_download_temp_file"
	ErrFailedToCreateTempDirectory                                                                                    Code = "failed_to_create_temp_directory"
	ErrFailedToDeleteCommand                                                                                          Code = "failed_to_delete_command"
	ErrFailedToDeleteFromSystemKeychain                                                                               Code = "failed_to_delete_from_system_keychain"
	ErrFailedToDeleteOldCommand                                                                                       Code = "failed_to_delete_old_command"
	ErrFailedToExtract                                                                                                Code = "failed_to_extract"
	ErrFailedToGenerateProbeToken                                                                                     Code = "failed_to_generate_probe_token"
	ErrFailedToImportCronTasks                                                                                        Code = "failed_to_import_cron_tasks"
	ErrFailedToInstallPlugin                                                                                          Code = "failed_to_install_plugin"
	ErrFailedToLoadConfigurationWritesAreBlockedToAvoidOverwritingItFixItAndRestart                                   Code = "failed_to_load_configuration_writes_are_blocked_to_avoid_overwriting_it_fix_it_and_restart"
	ErrFailedToLoadSessionWritesAreBlockedToAvoidOverwritingTheFile                                                   Code = "failed_to_load_session_writes_are_blocked_to_avoid_overwriting_the_file"
	ErrFailedToLoadTaskFileAddingTasksIsBlockedToAvoidOverwritingItFixItAndRestart                                    Code = "failed_to_load_task_file_adding_tasks_is_blocked_to_avoid_overwriting_it_fix_it_and_restart"
	ErrFailedToLoadTaskFileModificationsAreBlockedToAvoidOverwritingItFixItAndRestart                                 Code = "failed_to_load_task_file_modifications_are_blocked_to_avoid_overwriting_it_fix_it_and_restart"
	ErrFailedToMoveDownloadedFile                                                                                     Code = "failed_to_move_downloaded_file"
	ErrFailedToMoveSkillDirectory                                                                                     Code = "failed_to_move_skill_directory"
	ErrFailedToOpenArchive                                                                                            Code = "failed_to_open_archive"
	ErrFailedToOpenBackup                                                                                             Code = "failed_to_open_backup"
	ErrFailedToOpenMailDataChannel                                                                                    Code = "failed_to_open_mail_data_channel"
	ErrFailedToParse                                                                                                  Code = "failed_to_parse"
	ErrFailedToParseAnthropicResponse                                                                                 Code = "failed_to_parse_anthropic_response"
	ErrFailedToParseAnthropicStreamEvent                                                                              Code = "failed_to_parse_anthropic_stream_event"
	ErrFailedToParseAnthropicStreamingToolArguments                                                                   Code = "failed_to_parse_anthropic_streaming_tool_arguments"
	ErrFailedToParseBackupConfig                                                                                      Code = "failed_to_parse_backup_config"
	ErrFailedToParseFrontmatter                                                                                       Code = "failed_to_parse_frontmatter"
	ErrFailedToParseGitUrl                                                                                            Code = "failed_to_parse_git_url"
	ErrFailedToParseLocalMarketplaceDirectory                                                                         Code = "failed_to_parse_local_marketplace_directory"
	ErrFailedToParseMarketplaceManifest                                                                               Code = "failed_to_parse_marketplace_manifest"
	ErrFailedToParseModelList                                                                                         Code = "failed_to_parse_model_list"
	ErrFailedToParseOauthSession                                                                                      Code = "failed_to_parse_oauth_session"
	ErrFailedToParsePluginManifest                                                                                    Code = "failed_to_parse_plugin_manifest"
	ErrFailedToParsePluginRecords                                                                                     Code = "failed_to_parse_plugin_records"
	ErrFailedToParsePluginSource                                                                                      Code = "failed_to_parse_plugin_source"
	ErrFailedToParseResponsesCompletionEvent                                                                          Code = "failed_to_parse_responses_completion_event"
	ErrFailedToParseResponsesResponse                                                                                 Code = "failed_to_parse_responses_response"
	ErrFailedToParseResponsesStreamEvent                                                                              Code = "failed_to_parse_responses_stream_event"
	ErrFailedToParseUpdateInfo                                                                                        Code = "failed_to_parse_update_info"
	ErrFailedToRead                                                                                                   Code = "failed_to_read"
	ErrFailedToReadBody                                                                                               Code = "failed_to_read_body"
	ErrFailedToReadBuiltInSkill                                                                                       Code = "failed_to_read_built_in_skill"
	ErrFailedToReadBuiltInSkills                                                                                      Code = "failed_to_read_built_in_skills"
	ErrFailedToReadConfiguration                                                                                      Code = "failed_to_read_configuration"
	ErrFailedToReadExistingModelKeysSaveAborted                                                                       Code = "failed_to_read_existing_model_keys_save_aborted"
	ErrFailedToReadFirstLine                                                                                          Code = "failed_to_read_first_line"
	ErrFailedToReadKeychainFile                                                                                       Code = "failed_to_read_keychain_file"
	ErrFailedToReadMarketplaceManifest                                                                                Code = "failed_to_read_marketplace_manifest"
	ErrFailedToReadPluginManifest                                                                                     Code = "failed_to_read_plugin_manifest"
	ErrFailedToReadPluginRecords                                                                                      Code = "failed_to_read_plugin_records"
	ErrFailedToReadSession                                                                                            Code = "failed_to_read_session"
	ErrFailedToReadSkillMd                                                                                            Code = "failed_to_read_skill_md"
	ErrFailedToReadSkillsDirectory                                                                                    Code = "failed_to_read_skills_directory"
	ErrFailedToReadSystemKeychain                                                                                     Code = "failed_to_read_system_keychain"
	ErrFailedToReadUpdateInfo                                                                                         Code = "failed_to_read_update_info"
	ErrFailedToRemoveMarketplaceCache                                                                                 Code = "failed_to_remove_marketplace_cache"
	ErrFailedToRemoveMemoryFile                                                                                       Code = "failed_to_remove_memory_file"
	ErrFailedToRemovePersonaFile                                                                                      Code = "failed_to_remove_persona_file"
	ErrFailedToRemovePluginDirectory                                                                                  Code = "failed_to_remove_plugin_directory"
	ErrFailedToReplaceBuiltInSkill                                                                                    Code = "failed_to_replace_built_in_skill"
	ErrFailedToReplaceDirectory                                                                                       Code = "failed_to_replace_directory"
	ErrFailedToReplaceDirectoryRestoringOldDirectoryAlsoFailedBackupKeptAt                                            Code = "failed_to_replace_directory_restoring_old_directory_also_failed_backup_kept_at"
	ErrFailedToRestoreOldDirectoryBackupKeptAt                                                                        Code = "failed_to_restore_old_directory_backup_kept_at"
	ErrFailedToSaveArchive                                                                                            Code = "failed_to_save_archive"
	ErrFailedToSaveModelKey                                                                                           Code = "failed_to_save_model_key"
	ErrFailedToSaveOauthToken                                                                                         Code = "failed_to_save_oauth_token"
	ErrFailedToSaveSessionFile                                                                                        Code = "failed_to_save_session_file"
	ErrFailedToSaveWorkspaceState                                                                                     Code = "failed_to_save_workspace_state"
	ErrFailedToSerializeExtrabodyField                                                                                Code = "failed_to_serialize_extrabody_field"
	ErrFailedToSerializeKeychain                                                                                      Code = "failed_to_serialize_keychain"
	ErrFailedToSerializeOauthSession                                                                                  Code = "failed_to_serialize_oauth_session"
	ErrFailedToSetDownloadedFilePermissions                                                                           Code = "failed_to_set_downloaded_file_permissions"
	ErrFailedToSetRecipient                                                                                           Code = "failed_to_set_recipient"
	ErrFailedToSetSender                                                                                              Code = "failed_to_set_sender"
	ErrFailedToStart                                                                                                  Code = "failed_to_start"
	ErrFailedToStartGitNetworkProxy                                                                                   Code = "failed_to_start_git_network_proxy"
	ErrFailedToStartOauthAuthorization                                                                                Code = "failed_to_start_oauth_authorization"
	ErrFailedToStartOauthLocalCallbackListener                                                                        Code = "failed_to_start_oauth_local_callback_listener"
	ErrFailedToSubmitEmail                                                                                            Code = "failed_to_submit_email"
	ErrFailedToSyncDownloadedFile                                                                                     Code = "failed_to_sync_downloaded_file"
	ErrFailedToWrite                                                                                                  Code = "failed_to_write"
	ErrFailedToWriteBackupFile                                                                                        Code = "failed_to_write_backup_file"
	ErrFailedToWriteCommand                                                                                           Code = "failed_to_write_command"
	ErrFailedToWriteCronFile                                                                                          Code = "failed_to_write_cron_file"
	ErrFailedToWriteDownloadedFile                                                                                    Code = "failed_to_write_downloaded_file"
	ErrFailedToWriteEmail                                                                                             Code = "failed_to_write_email"
	ErrFailedToWriteKeychainFile                                                                                      Code = "failed_to_write_keychain_file"
	ErrFailedToWriteSystemKeychain                                                                                    Code = "failed_to_write_system_keychain"
	ErrFallbackModelDoesNotExistOrIsDisabled                                                                          Code = "fallback_model_does_not_exist_or_is_disabled"
	ErrFileExceedsMbLimit                                                                                             Code = "file_exceeds_mb_limit"
	ErrFileExceedsTheMbSingleFileLimit                                                                                Code = "file_exceeds_the_mb_single_file_limit"
	ErrFileInBackupIsTooLarge                                                                                         Code = "file_in_backup_is_too_large"
	ErrFileKeychainHasNoConfiguredPath                                                                                Code = "file_keychain_has_no_configured_path"
	ErrFirstLineMustBeADelimiter                                                                                      Code = "first_line_must_be_a_delimiter"
	ErrFrontmatterCannotBeEmpty                                                                                       Code = "frontmatter_cannot_be_empty"
	ErrFrontmatterIsMissingTheClosingDelimiter                                                                        Code = "frontmatter_is_missing_the_closing_delimiter"
	ErrFrontmatterMustContainANameField                                                                               Code = "frontmatter_must_contain_a_name_field"
	ErrGitExecutableNotFoundPleaseInstallGitFirst                                                                     Code = "git_executable_not_found_please_install_git_first"
	ErrGitRepositoryUrlIsNotAllowed                                                                                   Code = "git_repository_url_is_not_allowed"
	ErrGitSubdirSourceIsMissingPath                                                                                   Code = "git_subdir_source_is_missing_path"
	ErrGitUrlContainsIllegalControlCharacters                                                                         Code = "git_url_contains_illegal_control_characters"
	ErrGitUrlIsEmpty                                                                                                  Code = "git_url_is_empty"
	ErrGitUrlIsMissingAHost                                                                                           Code = "git_url_is_missing_a_host"
	ErrGitUrlMustNotEmbedUsernamePasswordCredentials                                                                  Code = "git_url_must_not_embed_username_password_credentials"
	ErrGitUrlProtocolIsNotAllowedOnlyHttpHttps                                                                        Code = "git_url_protocol_is_not_allowed_only_http_https"
	ErrGithubReleaseIsMissingTagName                                                                                  Code = "github_release_is_missing_tag_name"
	ErrGithubSourceMustBeOwnerRepo                                                                                    Code = "github_source_must_be_owner_repo"
	ErrHasNoResolutionResult                                                                                          Code = "has_no_resolution_result"
	ErrHostNameIsEmpty                                                                                                Code = "host_name_is_empty"
	ErrHttpClientIsNil                                                                                                Code = "http_client_is_nil"
	ErrHttpHeaderMustBeKeyValueGot                                                                                    Code = "http_header_must_be_key_value_got"
	ErrImageAttachmentCannotBeADirectory                                                                              Code = "image_attachment_cannot_be_a_directory"
	ErrImageCannotBeRead                                                                                              Code = "image_cannot_be_read"
	ErrImageDoesNotMatchItsExtensionOrIsCorrupted                                                                     Code = "image_does_not_match_its_extension_or_is_corrupted"
	ErrImageExceedsMb                                                                                                 Code = "image_exceeds_mb"
	ErrInvalidApprovalMode                                                                                            Code = "invalid_approval_mode"
	ErrInvalidArgumentsForToolCallIdName                                                                              Code = "invalid_arguments_for_tool_call_id_name"
	ErrInvalidBackupManifest                                                                                          Code = "invalid_backup_manifest"
	ErrInvalidCommandNameOnlyLowercaseLettersDigitsAndHyphens164CharsStartingAndEndingWithALetterOrDigit              Code = "invalid_command_name_only_lowercase_letters_digits_and_hyphens_1_64_chars_starting_and_ending_with_a_letter_or_digit"
	ErrInvalidGitRef                                                                                                  Code = "invalid_git_ref"
	ErrInvalidHeaderNameOrValue                                                                                       Code = "invalid_header_name_or_value"
	ErrInvalidMarketplaceName                                                                                         Code = "invalid_marketplace_name"
	ErrInvalidMarketplaceName3                                                                                        Code = "invalid_marketplace_name_3"
	ErrInvalidMatcherRegex                                                                                            Code = "invalid_matcher_regex"
	ErrInvalidOauthAuthorizationUrl                                                                                   Code = "invalid_oauth_authorization_url"
	ErrInvalidOauthSecretId                                                                                           Code = "invalid_oauth_secret_id"
	ErrInvalidPluginName                                                                                              Code = "invalid_plugin_name"
	ErrInvalidPluginName3                                                                                             Code = "invalid_plugin_name_3"
	ErrInvalidPluginNameInMarketplace                                                                                 Code = "invalid_plugin_name_in_marketplace"
	ErrInvalidRemoteServerUrlMustBeHttpHttpsWithAHost                                                                 Code = "invalid_remote_server_url_must_be_http_https_with_a_host"
	ErrInvalidSessionId                                                                                               Code = "invalid_session_id"
	ErrInvalidSha256Format                                                                                            Code = "invalid_sha256_format"
	ErrInvalidSkillName                                                                                               Code = "invalid_skill_name"
	ErrInvalidSourceDirectoryForPlugin                                                                                Code = "invalid_source_directory_for_plugin"
	ErrInvalidSubagentNameOnlyLowercaseLettersDigitsAndHyphens164Chars                                                Code = "invalid_subagent_name_only_lowercase_letters_digits_and_hyphens_1_64_chars"
	ErrInvalidSubdirectory                                                                                            Code = "invalid_subdirectory"
	ErrInvalidSubdirectoryInPlugin                                                                                    Code = "invalid_subdirectory_in_plugin"
	ErrInvalidSubdirectoryPath                                                                                        Code = "invalid_subdirectory_path"
	ErrInvalidTimezoneUseAnIanaNameSuchAsAsiaShanghai                                                                 Code = "invalid_timezone_use_an_iana_name_such_as_asia_shanghai"
	ErrInvalidUpdateUrl                                                                                               Code = "invalid_update_url"
	ErrKeepAtLeastOneModel                                                                                            Code = "keep_at_least_one_model"
	ErrKeychainFileIsCorruptedAndBackupFailed                                                                         Code = "keychain_file_is_corrupted_and_backup_failed"
	ErrMalformedCommandFrontmatter                                                                                    Code = "malformed_command_frontmatter"
	ErrMalformedFrontmatterClosingDelimiter                                                                           Code = "malformed_frontmatter_closing_delimiter"
	ErrMalformedFrontmatterLine                                                                                       Code = "malformed_frontmatter_line"
	ErrMarketplaceDirectoryMustNotOverlapPluginDataDirectory                                                          Code = "marketplace_directory_must_not_overlap_plugin_data_directory"
	ErrMarketplaceDoesNotExist                                                                                        Code = "marketplace_does_not_exist"
	ErrMarketplaceHasDuplicatePlugins                                                                                 Code = "marketplace_has_duplicate_plugins"
	ErrMarketplaceHasNoPluginEntries                                                                                  Code = "marketplace_has_no_plugin_entries"
	ErrMarketplaceNameMismatchRecordedManifest                                                                        Code = "marketplace_name_mismatch_recorded_manifest"
	ErrMarketplaceNameMismatchRecordedRemoteManifest                                                                  Code = "marketplace_name_mismatch_recorded_remote_manifest"
	ErrMarketplacePluginHasAnInvalidSource                                                                            Code = "marketplace_plugin_has_an_invalid_source"
	ErrMarketplaceSourceIsRequired                                                                                    Code = "marketplace_source_is_required"
	ErrMarketplaceSourceMustBeALocalDirectoryOwnerRepoOrAnHttpSGitUrl                                                 Code = "marketplace_source_must_be_a_local_directory_owner_repo_or_an_http_s_git_url"
	ErrMcpServerDoesNotExist                                                                                          Code = "mcp_server_does_not_exist"
	ErrMcpServerIsMissingAnOauthSecretId                                                                              Code = "mcp_server_is_missing_an_oauth_secret_id"
	ErrMemoryExceedsKbCurrentlyKbShortenItBeforeSaving                                                                Code = "memory_exceeds_kb_currently_kb_shorten_it_before_saving"
	ErrMemoryFileIsNotARegularFile                                                                                    Code = "memory_file_is_not_a_regular_file"
	ErrMessageCannotBeEmpty                                                                                           Code = "message_cannot_be_empty"
	ErrMessageRecordIsMissingValidData                                                                                Code = "message_record_is_missing_valid_data"
	ErrMissingClosingDelimiter                                                                                        Code = "missing_closing_delimiter"
	ErrModelConcurrencyLimitCannotBeNegative                                                                          Code = "model_concurrency_limit_cannot_be_negative"
	ErrModelConfigurationInTheBackupIsInvalid                                                                         Code = "model_configuration_in_the_backup_is_invalid"
	ErrModelContextWindowCannotBeNegative                                                                             Code = "model_context_window_cannot_be_negative"
	ErrModelFrequencyPenaltyMustBeANumberFrom2To2                                                                     Code = "model_frequency_penalty_must_be_a_number_from_2_to_2"
	ErrModelHasAnInvalidApiProtocol                                                                                   Code = "model_has_an_invalid_api_protocol"
	ErrModelHasAnInvalidHeader                                                                                        Code = "model_has_an_invalid_header"
	ErrModelHasAnInvalidProxyUrl                                                                                      Code = "model_has_an_invalid_proxy_url"
	ErrModelHasAnInvalidReasoningEffort                                                                               Code = "model_has_an_invalid_reasoning_effort"
	ErrModelHasAnInvalidResponseFormat                                                                                Code = "model_has_an_invalid_response_format"
	ErrModelHasAnInvalidToolChoice                                                                                    Code = "model_has_an_invalid_tool_choice"
	ErrModelIsDisabled                                                                                                Code = "model_is_disabled"
	ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel                                                                 Code = "model_is_disabled_and_cannot_be_set_as_the_current_model"
	ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel3                                                                Code = "model_is_disabled_and_cannot_be_set_as_the_current_model_3"
	ErrModelIsMissingAnApiKey                                                                                         Code = "model_is_missing_an_api_key"
	ErrModelIsMissingAnApiKey3                                                                                        Code = "model_is_missing_an_api_key_3"
	ErrModelIsNotInTheConfiguredList                                                                                  Code = "model_is_not_in_the_configured_list"
	ErrModelMaxTokensMustBeAPositiveInteger                                                                           Code = "model_max_tokens_must_be_a_positive_integer"
	ErrModelNameIsRequired                                                                                            Code = "model_name_is_required"
	ErrModelPresencePenaltyMustBeANumberFrom2To2                                                                      Code = "model_presence_penalty_must_be_a_number_from_2_to_2"
	ErrModelReasoningBudgetCannotBeNegative                                                                           Code = "model_reasoning_budget_cannot_be_negative"
	ErrModelTemperatureMustBeANumberFrom0To2                                                                          Code = "model_temperature_must_be_a_number_from_0_to_2"
	ErrModelTimeoutMustBeBetween0And3600Seconds                                                                       Code = "model_timeout_must_be_between_0_and_3600_seconds"
	ErrModelTopPMustBeANumberFrom0To1                                                                                 Code = "model_top_p_must_be_a_number_from_0_to_1"
	ErrNameIsRequired                                                                                                 Code = "name_is_required"
	ErrNameIsReserved                                                                                                 Code = "name_is_reserved"
	ErrNameMayOnlyContainLowercaseLettersAZDigits09AndHyphens                                                         Code = "name_may_only_contain_lowercase_letters_a_z_digits_0_9_and_hyphens"
	ErrNameMustBe164Characters                                                                                        Code = "name_must_be_1_64_characters"
	ErrNameMustBeASinglePathSegment                                                                                   Code = "name_must_be_a_single_path_segment"
	ErrNameMustNotBeAHiddenDirectoryName                                                                              Code = "name_must_not_be_a_hidden_directory_name"
	ErrNameMustNotContainConsecutiveHyphens                                                                           Code = "name_must_not_contain_consecutive_hyphens"
	ErrNameMustNotContainPathSeparators                                                                               Code = "name_must_not_contain_path_separators"
	ErrNameMustNotHaveLeadingOrTrailingWhitespace                                                                     Code = "name_must_not_have_leading_or_trailing_whitespace"
	ErrNameMustNotStartOrEndWithAHyphen                                                                               Code = "name_must_not_start_or_end_with_a_hyphen"
	ErrNoBackupPathSpecified                                                                                          Code = "no_backup_path_specified"
	ErrNoExportPathSpecified                                                                                          Code = "no_export_path_specified"
	ErrNoLogFilesAvailableToExport                                                                                    Code = "no_log_files_available_to_export"
	ErrNoLogFilesCouldBeExportedFoundAllReadsWritesFailedFirstError                                                   Code = "no_log_files_could_be_exported_found_all_reads_writes_failed_first_error"
	ErrNoQueuedMessages                                                                                               Code = "no_queued_messages"
	ErrNoUpdateSourceConfiguredSetOneInSettings                                                                       Code = "no_update_source_configured_set_one_in_settings"
	ErrNotADirectory                                                                                                  Code = "not_a_directory"
	ErrNotAValidDesktopAgentBackupManifestJsonIsMissing                                                               Code = "not_a_valid_desktop_agent_backup_manifest_json_is_missing"
	ErrOauthAndACustomAuthorizationHeaderCannotBothBeConfigured                                                       Code = "oauth_and_a_custom_authorization_header_cannot_both_be_configured"
	ErrOauthAuthorizationFailed                                                                                       Code = "oauth_authorization_failed"
	ErrOauthAuthorizationFailed3                                                                                      Code = "oauth_authorization_failed_3"
	ErrOauthAuthorizationUrlIsEmpty                                                                                   Code = "oauth_authorization_url_is_empty"
	ErrOauthAuthorizationUrlIsMissingTheStateParameter                                                                Code = "oauth_authorization_url_is_missing_the_state_parameter"
	ErrOauthCallbackIsMissingTheAuthorizationCode                                                                     Code = "oauth_callback_is_missing_the_authorization_code"
	ErrOauthForMcpServerRequiresSecretStorageWhichIsUnavailable                                                       Code = "oauth_for_mcp_server_requires_secret_storage_which_is_unavailable"
	ErrOauthIsOnlySupportedForRemoteMcpServersSseHttp                                                                 Code = "oauth_is_only_supported_for_remote_mcp_servers_sse_http"
	ErrOauthSessionIsEmpty                                                                                            Code = "oauth_session_is_empty"
	ErrOauthSessionIsMissingTheTokenEndpoint                                                                          Code = "oauth_session_is_missing_the_token_endpoint"
	ErrOneOffTaskIsMissingAnExecutionTime                                                                             Code = "one_off_task_is_missing_an_execution_time"
	ErrOneOffTasksMustSpecifyAnExecutionTime                                                                          Code = "one_off_tasks_must_specify_an_execution_time"
	ErrOnlyHttpHttpsIsSupportedGot                                                                                    Code = "only_http_https_is_supported_got"
	ErrOnlyImageAttachmentsAreSupported                                                                               Code = "only_image_attachments_are_supported"
	ErrOriginalCommandDoesNotExist                                                                                    Code = "original_command_does_not_exist"
	ErrOriginalCommandNameIsInvalid                                                                                   Code = "original_command_name_is_invalid"
	ErrOutsideWorkspaceApprovalModeIsRequired                                                                         Code = "outside_workspace_approval_mode_is_required"
	ErrPersonaExceedsKbCurrentlyKbShortenItBeforeSaving                                                               Code = "persona_exceeds_kb_currently_kb_shorten_it_before_saving"
	ErrPersonaFileIsNotARegularFile                                                                                   Code = "persona_file_is_not_a_regular_file"
	ErrPersonaSettingsAreNotInitialized                                                                               Code = "persona_settings_are_not_initialized"
	ErrPluginComesFromMarketplaceNot                                                                                  Code = "plugin_comes_from_marketplace_not"
	ErrPluginContainsALinkRejected                                                                                    Code = "plugin_contains_a_link_rejected"
	ErrPluginContainsANonRegularFileRejected                                                                          Code = "plugin_contains_a_non_regular_file_rejected"
	ErrPluginContainsNoValidSkillsInstallationRejected                                                                Code = "plugin_contains_no_valid_skills_installation_rejected"
	ErrPluginDirectoryDoesNotExist                                                                                    Code = "plugin_directory_does_not_exist"
	ErrPluginDirectoryExistsButIsNotRegistered                                                                        Code = "plugin_directory_exists_but_is_not_registered"
	ErrPluginDoesNotExist                                                                                             Code = "plugin_does_not_exist"
	ErrPluginFileCountExceedsLimit                                                                                    Code = "plugin_file_count_exceeds_limit"
	ErrPluginIsAlreadyInstalledUseUpdate                                                                              Code = "plugin_is_already_installed_use_update"
	ErrPluginManagerIsNotInitialized                                                                                  Code = "plugin_manager_is_not_initialized"
	ErrPluginPathIsNotADirectory                                                                                      Code = "plugin_path_is_not_a_directory"
	ErrPluginSizeExceedsLimitMb                                                                                       Code = "plugin_size_exceeds_limit_mb"
	ErrPluginWasNotFoundInMarketplace                                                                                 Code = "plugin_was_not_found_in_marketplace"
	ErrPluginWasNotInstalledFromAMarketplaceAndCannotBeUpdatedFromOne                                                 Code = "plugin_was_not_installed_from_a_marketplace_and_cannot_be_updated_from_one"
	ErrPortIsNotAllowed                                                                                               Code = "port_is_not_allowed"
	ErrProbeReadBackDoesNotMatchWhatWasWritten                                                                        Code = "probe_read_back_does_not_match_what_was_written"
	ErrProbeReadFailed                                                                                                Code = "probe_read_failed"
	ErrProbeWriteFailed                                                                                               Code = "probe_write_failed"
	ErrRecipientIsEmpty                                                                                               Code = "recipient_is_empty"
	ErrRefusedToInstallAPluginIntoADirectoryThatContainsItsSource                                                     Code = "refused_to_install_a_plugin_into_a_directory_that_contains_its_source"
	ErrRefusedToUpdateAPluginInADirectoryThatContainsItsSource                                                        Code = "refused_to_update_a_plugin_in_a_directory_that_contains_its_source"
	ErrRelativePathSourceIsMissingPath                                                                                Code = "relative_path_source_is_missing_path"
	ErrResolvesToANonPublicAddressRejected                                                                            Code = "resolves_to_a_non_public_address_rejected"
	ErrRestoringPluginDirectoryFailedBackupKeptAt                                                                     Code = "restoring_plugin_directory_failed_backup_kept_at"
	ErrSenderIsEmpty                                                                                                  Code = "sender_is_empty"
	ErrServerNameIsRequired                                                                                           Code = "server_name_is_required"
	ErrSessionDoesNotExist                                                                                            Code = "session_does_not_exist"
	ErrSessionIdIsRequired                                                                                            Code = "session_id_is_required"
	ErrSessionIsCorruptedWritesAreBlockedToAvoidOverwritingTheFile                                                    Code = "session_is_corrupted_writes_are_blocked_to_avoid_overwriting_the_file"
	ErrSha256VerificationFailedExpectedGot                                                                            Code = "sha256_verification_failed_expected_got"
	ErrShellArgumentsContainANewlineOrNulCannotRunSafelyUnderWindowsCmdExe                                            Code = "shell_arguments_contain_a_newline_or_nul_cannot_run_safely_under_windows_cmd_exe"
	ErrShellArgumentsContainANulCharacterCannotExecute                                                                Code = "shell_arguments_contain_a_nul_character_cannot_execute"
	ErrShellArgumentsContainWindowsCmdExeExpandsVarAndItCannotBeEscapedSafelyUseNonShellModeOrPutTheVariableInCommand Code = "shell_arguments_contain_windows_cmd_exe_expands_var_and_it_cannot_be_escaped_safely_use_non_shell_mode_or_put_the_variable_in_command"
	ErrShellCommandContainsANewlineOrNulCannotRunSafelyUnderWindowsCmdExe                                             Code = "shell_command_contains_a_newline_or_nul_cannot_run_safely_under_windows_cmd_exe"
	ErrShellCommandContainsANulCharacterCannotExecute                                                                 Code = "shell_command_contains_a_nul_character_cannot_execute"
	ErrSkillMdMustNotBeALinkOrNonRegularFile                                                                          Code = "skill_md_must_not_be_a_link_or_non_regular_file"
	ErrSkillMdMustNotBeALinkOrNonRegularFile3                                                                         Code = "skill_md_must_not_be_a_link_or_non_regular_file_3"
	ErrSkillMdMustNotGoThroughALink                                                                                   Code = "skill_md_must_not_go_through_a_link"
	ErrSkillMdNameDoesNotMatchArchiveDirectoryName                                                                    Code = "skill_md_name_does_not_match_archive_directory_name"
	ErrSkillMdNameDoesNotMatchDirectoryName                                                                           Code = "skill_md_name_does_not_match_directory_name"
	ErrSkillMdValidationFailed                                                                                        Code = "skill_md_validation_failed"
	ErrSkillPathMustNotBeALinkOrNonDirectory                                                                          Code = "skill_path_must_not_be_a_link_or_non_directory"
	ErrSkillToEditDoesNotExist                                                                                        Code = "skill_to_edit_does_not_exist"
	ErrSkillsDirectoryMustNotBeALinkOrANonDirectory                                                                   Code = "skills_directory_must_not_be_a_link_or_a_non_directory"
	ErrSkillsDirectoryMustNotBeALinkOrNonDirectory                                                                    Code = "skills_directory_must_not_be_a_link_or_non_directory"
	ErrSkillsDirectoryMustNotGoThroughALink                                                                           Code = "skills_directory_must_not_go_through_a_link"
	ErrSkillsProvidedByAPluginCannotBeDeleted                                                                         Code = "skills_provided_by_a_plugin_cannot_be_deleted"
	ErrSkillsProvidedByAPluginCannotBeEdited                                                                          Code = "skills_provided_by_a_plugin_cannot_be_edited"
	ErrSmtpAuthenticationFailed                                                                                       Code = "smtp_authentication_failed"
	ErrSmtpIsIncompleteServerPortAccountAndPasswordAreRequired                                                        Code = "smtp_is_incomplete_server_port_account_and_password_are_required"
	ErrSourceIsMissingUrl                                                                                             Code = "source_is_missing_url"
	ErrStarttlsUpgradeFailed                                                                                          Code = "starttls_upgrade_failed"
	ErrStdioModeRequiresACommand                                                                                      Code = "stdio_mode_requires_a_command"
	ErrSubagentDescriptionExceedsTheCharacterLimit                                                                    Code = "subagent_description_exceeds_the_character_limit"
	ErrSubagentDoesNotExist                                                                                           Code = "subagent_does_not_exist"
	ErrSubagentHasAnInvalidSkillEntry                                                                                 Code = "subagent_has_an_invalid_skill_entry"
	ErrSubagentHasAnInvalidToolEntry                                                                                  Code = "subagent_has_an_invalid_tool_entry"
	ErrSubagentMaxTurnsIsInvalidMustBeBetween1And0UsesTheDefaultTurns                                                 Code = "subagent_max_turns_is_invalid_must_be_between_1_and_0_uses_the_default_turns"
	ErrSubagentMcpServersDoNotAcceptWildcardPickSpecificServers                                                       Code = "subagent_mcp_servers_do_not_accept_wildcard_pick_specific_servers"
	ErrSubagentNameIsRequired                                                                                         Code = "subagent_name_is_required"
	ErrSubagentNameIsReservedForTheBuiltInDefaultSubagentChooseAnotherName                                            Code = "subagent_name_is_reserved_for_the_built_in_default_subagent_choose_another_name"
	ErrSubagentPromptExceedsThe64KbLimit                                                                              Code = "subagent_prompt_exceeds_the_64_kb_limit"
	ErrSubdirectoryDoesNotExist                                                                                       Code = "subdirectory_does_not_exist"
	ErrSystemKeychainIsNotSupportedOnPlatform                                                                         Code = "system_keychain_is_not_supported_on_platform"
	ErrTaskFileIsInDegradedStateRepairItAndRestart                                                                    Code = "task_file_is_in_degraded_state_repair_it_and_restart"
	ErrTaskHasAnInvalidCronExpression                                                                                 Code = "task_has_an_invalid_cron_expression"
	ErrTaskHasInvalidStatus                                                                                           Code = "task_has_invalid_status"
	ErrTaskHasInvalidType                                                                                             Code = "task_has_invalid_type"
	ErrTaskIdIsRequired                                                                                               Code = "task_id_is_required"
	ErrTaskPromptCannotBeEmpty                                                                                        Code = "task_prompt_cannot_be_empty"
	ErrTheAppIsShuttingDownCannotInsertAMessage                                                                       Code = "the_app_is_shutting_down_cannot_insert_a_message"
	ErrTheCurrentAgentDoesNotSupportSendingQueuedMessagesImmediately                                                  Code = "the_current_agent_does_not_support_sending_queued_messages_immediately"
	ErrTheCurrentTurnIsStopping                                                                                       Code = "the_current_turn_is_stopping"
	ErrTheCurrentTurnIsWrappingUpPleaseSendAgainLater                                                                 Code = "the_current_turn_is_wrapping_up_please_send_again_later"
	ErrTheDefaultSubagentNameIsFixedToAndCannotBeChanged                                                              Code = "the_default_subagent_name_is_fixed_to_and_cannot_be_changed"
	ErrThePreviousTurnIsStillRunningOrTheAppIsShuttingDownPleaseTryAgainLater                                         Code = "the_previous_turn_is_still_running_or_the_app_is_shutting_down_please_try_again_later"
	ErrTheQueuedMessageHasAlreadyTakenEffectNoNeedToSendNow                                                           Code = "the_queued_message_has_already_taken_effect_no_need_to_send_now"
	ErrThereIsNoTurnInProgress                                                                                        Code = "there_is_no_turn_in_progress"
	ErrThisSessionHasNoTurnsToExport                                                                                  Code = "this_session_has_no_turns_to_export"
	ErrTimeoutSecondsCannotBeNegative                                                                                 Code = "timeout_seconds_cannot_be_negative"
	ErrTooManyRedirectsMoreThan                                                                                       Code = "too_many_redirects_more_than"
	ErrToolNameIsRequired                                                                                             Code = "tool_name_is_required"
	ErrTotalImageAttachmentSizeExceedsMb                                                                              Code = "total_image_attachment_size_exceeds_mb"
	ErrTurnRecordIsMissingData                                                                                        Code = "turn_record_is_missing_data"
	ErrUnknownEventSupportedUserpromptsubmitPretoolusePosttooluseStopSessionstartSessionendPrecompactSubagentstop     Code = "unknown_event_supported_userpromptsubmit_pretooluse_posttooluse_stop_sessionstart_sessionend_precompact_subagentstop"
	ErrUnknownFailurePolicySupportedBlockAllow                                                                        Code = "unknown_failure_policy_supported_block_allow"
	ErrUnknownRecordType                                                                                              Code = "unknown_record_type"
	ErrUnknownTaskType                                                                                                Code = "unknown_task_type"
	ErrUnrecognizedUpdateInfoMissingTagNameOrVersion                                                                  Code = "unrecognized_update_info_missing_tag_name_or_version"
	ErrUnsupportedMcpAuthType                                                                                         Code = "unsupported_mcp_auth_type"
	ErrUnsupportedMcpTransport                                                                                        Code = "unsupported_mcp_transport"
	ErrUnsupportedPluginSourceType                                                                                    Code = "unsupported_plugin_source_type"
	ErrUpdateInfoExceedsBytes                                                                                         Code = "update_info_exceeds_bytes"
	ErrUpdateSourceMustBeAnHttpHttpsUrl                                                                               Code = "update_source_must_be_an_http_https_url"
	ErrUpdateSourceRequestFailed                                                                                      Code = "update_source_request_failed"
	ErrUpdateSourceReturnedStatus                                                                                     Code = "update_source_returned_status"
	ErrUpdateSourceUrlIsEmpty                                                                                         Code = "update_source_url_is_empty"
	ErrUrlIsEmpty                                                                                                     Code = "url_is_empty"
	ErrUrlIsMissingAHost                                                                                              Code = "url_is_missing_a_host"
	ErrUrlMustNotContainAUsernamePassword                                                                             Code = "url_must_not_contain_a_username_password"
	ErrUtilityModelDoesNotExistOrIsDisabled                                                                           Code = "utility_model_does_not_exist_or_is_disabled"
	ErrWebFetchCannotParseUrl                                                                                         Code = "web_fetch_cannot_parse_url"
	ErrWebFetchFailedToReadResponse                                                                                   Code = "web_fetch_failed_to_read_response"
	ErrWebFetchRequestFailed                                                                                          Code = "web_fetch_request_failed"
	ErrWebFetchUnsupportedContentType                                                                                 Code = "web_fetch_unsupported_content_type"
	ErrWebFetchUrlIsRequired                                                                                          Code = "web_fetch_url_is_required"
	ErrWebSearchBraveApiKeyIsNotConfigured                                                                            Code = "web_search_brave_api_key_is_not_configured"
	ErrWebSearchFailedToParseBraveResponse                                                                            Code = "web_search_failed_to_parse_brave_response"
	ErrWebSearchFailedToParseDuckduckgoPage                                                                           Code = "web_search_failed_to_parse_duckduckgo_page"
	ErrWebSearchFailedToParseTavilyResponse                                                                           Code = "web_search_failed_to_parse_tavily_response"
	ErrWebSearchFailedToReadResponse                                                                                  Code = "web_search_failed_to_read_response"
	ErrWebSearchInvalidEndpointUrl                                                                                    Code = "web_search_invalid_endpoint_url"
	ErrWebSearchQueryIsRequired                                                                                       Code = "web_search_query_is_required"
	ErrWebSearchRequestFailed                                                                                         Code = "web_search_request_failed"
	ErrWebSearchTavilyApiKeyIsNotConfigured                                                                           Code = "web_search_tavily_api_key_is_not_configured"
	ErrWorkspaceDirectoryIsRequired                                                                                   Code = "workspace_directory_is_required"
	ErrWorkspaceIsNotInitialized                                                                                      Code = "workspace_is_not_initialized"
	ErrWorkspaceMustNotBeInsideOrContainTheDataDirectory                                                              Code = "workspace_must_not_be_inside_or_contain_the_data_directory"
)

// catalog 是全部错误码的中英文模板；两种语言的 fmt 占位符数量与顺序必须一致。
var catalog = map[Code]message{
	ErrACronJobIsRunningCannotImportABackupNow: {
		zh: "有定时任务正在运行，暂不能导入备份",
		en: "A cron job is running; cannot import a backup now",
	},
	ErrACronJobIsRunningCannotSwitchWorkspaceNow: {
		zh: "有定时任务正在运行，暂不能切换工作区",
		en: "A cron job is running; cannot switch workspace now",
	},
	ErrAQueuedMessageIsAlreadyWaitingToBeSent: {
		zh: "已有等待发送的消息",
		en: "A queued message is already waiting to be sent",
	},
	ErrASkillWithTheSameNameAlreadyExists: {
		zh: "已存在同名技能：%s",
		en: "A skill with the same name already exists: %s",
	},
	ErrATurnIsRunningCannotSwitchWorkspaceNow: {
		zh: "有回合正在运行，暂不能切换工作区",
		en: "A turn is running; cannot switch workspace now",
	},
	ErrATurnIsRunningWaitForItToFinishBeforeImportingABackup: {
		zh: "有回合正在运行，请等待回合结束后再导入备份",
		en: "A turn is running; wait for it to finish before importing a backup",
	},
	ErrATurnOrCronJobIsRunningCannotSwitchWorkspaceNow: {
		zh: "有回合或定时任务正在运行，暂不能切换工作区",
		en: "A turn or cron job is running; cannot switch workspace now",
	},
	ErrAccountIsRequired: {
		zh: "account 不能为空",
		en: "account is required",
	},
	ErrAddressContainsAnIllegalNewline: {
		zh: "%s 地址含非法换行符",
		en: "%s address contains an illegal newline",
	},
	ErrAgentIsNotInitialized: {
		zh: "代理未初始化",
		en: "Agent is not initialized",
	},
	ErrApiResponseExceedsTheSizeLimit: {
		zh: "API 响应超过大小上限",
		en: "API response exceeds the size limit",
	},
	ErrApiStreamingResponseExceedsTheSizeLimit: {
		zh: "API 流式响应超过大小上限",
		en: "API streaming response exceeds the size limit",
	},
	ErrApprovalTargetIsRequired: {
		zh: "审批对象不能为空",
		en: "Approval target is required",
	},
	ErrArchiveContainsAnIllegalPath: {
		zh: "压缩包含非法路径: %q",
		en: "Archive contains an illegal path: %q",
	},
	ErrArchiveContainsMultipleTopLevelEntriesOrLooseFilesOnlyASingleSkillCanBeImported: {
		zh: "压缩包含多个顶层目录或散落文件，只支持导入单个技能",
		en: "Archive contains multiple top-level entries or loose files; only a single skill can be imported",
	},
	ErrArchiveDoesNotContainSkillMd: {
		zh: "压缩包内没有 SKILL.md",
		en: "Archive does not contain SKILL.md",
	},
	ErrArchiveFileCountExceedsLimit: {
		zh: "压缩包文件数超过上限 %d",
		en: "Archive file count exceeds limit %d",
	},
	ErrArchiveIsEmpty: {
		zh: "压缩包为空",
		en: "Archive is empty",
	},
	ErrArgumentsAreNotAValidJsonObject: {
		zh: "参数不是合法 JSON 对象：%w",
		en: "Arguments are not a valid JSON object: %w",
	},
	ErrArgumentsMustBeAJsonObjectNotNull: {
		zh: "参数必须是 JSON 对象，不能是 null",
		en: "Arguments must be a JSON object, not null",
	},
	ErrAskUserAtMostOptions: {
		zh: "ask_user: options 最多 %d 个",
		en: "ask_user: at most %d options",
	},
	ErrAskUserDuplicateOption: {
		zh: "ask_user: 选项 %q 重复",
		en: "ask_user: duplicate option %q",
	},
	ErrAskUserOptionExceedsCharacters: {
		zh: "ask_user: 选项 %q 超过 %d 字符",
		en: "ask_user: option %q exceeds %d characters",
	},
	ErrAskUserOptionsCannotBeEmpty: {
		zh: "ask_user: 选项不能为空",
		en: "ask_user: options cannot be empty",
	},
	ErrAskUserQuestionCannotExceedCharacters: {
		zh: "ask_user: question 不能超过 %d 字符",
		en: "ask_user: question cannot exceed %d characters",
	},
	ErrAskUserQuestionIsRequired: {
		zh: "ask_user: question 不能为空",
		en: "ask_user: question is required",
	},
	ErrAtMostImageAttachments: {
		zh: "图片附件最多 %d 个",
		en: "At most %d image attachments",
	},
	ErrBackupConfigIsNotValidJson: {
		zh: "备份配置不是合法 JSON：%w",
		en: "Backup config is not valid JSON: %w",
	},
	ErrBackupContainsAnIllegalPath: {
		zh: "备份包含非法路径：%s",
		en: "Backup contains an illegal path: %s",
	},
	ErrBackupFileCountExceedsLimit: {
		zh: "备份文件数超过上限 %d",
		en: "Backup file count exceeds limit %d",
	},
	ErrBackupTotalSizeExceedsTheLimit: {
		zh: "备份总大小超过上限",
		en: "Backup total size exceeds the limit",
	},
	ErrBuiltInSkillCannotBeDeleted: {
		zh: "内置技能不可删除：%s",
		en: "Built-in skill cannot be deleted: %s",
	},
	ErrBuiltInSkillCannotBeEdited: {
		zh: "内置技能不可编辑：%s",
		en: "Built-in skill cannot be edited: %s",
	},
	ErrBuiltInSkillDirectoryDoesNotMatchFrontmatterName: {
		zh: "内置技能目录 %q 与 frontmatter.name %q 不一致",
		en: "Built-in skill directory %q does not match frontmatter.name %q",
	},
	ErrBuiltInSkillHasAnInvalidSkillMd: {
		zh: "内置技能 %q 的 SKILL.md 不合规: %w",
		en: "Built-in skill %q has an invalid SKILL.md: %w",
	},
	ErrBuiltInSkillIsMissingSkillMd: {
		zh: "内置技能 %q 缺少 SKILL.md",
		en: "Built-in skill %q is missing SKILL.md",
	},
	ErrCannotAccessDirectory: {
		zh: "无法访问目录 %s：%w",
		en: "Cannot access directory %s: %w",
	},
	ErrCannotOpenABrowserForOauthAuthorizationOfMcpServerOpeningLinksIsNotSupportedHere: {
		zh: "无法打开浏览器完成 MCP 服务器 '%s' 的 OAuth 授权（当前环境不支持打开链接）",
		en: "Cannot open a browser for OAuth authorization of MCP server '%s' (opening links is not supported here)",
	},
	ErrCannotParseTimeUse202611252200OrRfc3339: {
		zh: "无法解析时刻 %q，请用 2026-11-25 22:00 或 RFC3339 格式",
		en: "Cannot parse time %q; use 2026-11-25 22:00 or RFC3339",
	},
	ErrCommandContentExceedsMbLimit: {
		zh: "命令内容超过 %dMB 上限",
		en: "Command content exceeds %d MB limit",
	},
	ErrCommandDirectoryIsNotInitialized: {
		zh: "命令目录未初始化",
		en: "Command directory is not initialized",
	},
	ErrCommandDoesNotExist: {
		zh: "命令 %q 不存在",
		en: "Command %q does not exist",
	},
	ErrCommandFilesMustStartWithYamlFrontmatter: {
		zh: "命令文件必须以 YAML frontmatter 开头",
		en: "Command files must start with YAML frontmatter",
	},
	ErrCommandIsRequired: {
		zh: "命令不能为空",
		en: "Command is required",
	},
	ErrCommandNameIsInvalid: {
		zh: "命令名称 %q 非法",
		en: "Command name %q is invalid",
	},
	ErrCompatibilityCannotExceed500Characters: {
		zh: "compatibility 不能超过 500 个字符",
		en: "compatibility cannot exceed 500 characters",
	},
	ErrConfigFileTopLevelMustBeAJsonObject: {
		zh: "配置文件顶层必须是 JSON 对象",
		en: "Config file top level must be a JSON object",
	},
	ErrConfigurationFailedToLoadWritesAreBlocked: {
		zh: "当前配置加载失败，已阻止写入",
		en: "Configuration failed to load; writes are blocked",
	},
	ErrConfigurationIsNotInitialized: {
		zh: "配置未初始化",
		en: "Configuration is not initialized",
	},
	ErrCronDefinitionsAreNotAValidJsonArray: {
		zh: "定时任务定义不是合法 JSON 数组：%w",
		en: "Cron definitions are not a valid JSON array: %w",
	},
	ErrCronDefinitionsInTheBackupAreInvalidNothingWasImported: {
		zh: "备份中的定时任务定义无效，未导入任何内容：%w",
		en: "Cron definitions in the backup are invalid; nothing was imported: %w",
	},
	ErrCronSchedulerIsNotInitialized: {
		zh: "定时任务调度器未初始化",
		en: "Cron scheduler is not initialized",
	},
	ErrCurrentModelIsNotInTheList: {
		zh: "当前模型 %q 不在列表中",
		en: "Current model %q is not in the list",
	},
	ErrDefaultApprovalModeIsRequired: {
		zh: "默认审批模式不能为空",
		en: "Default approval mode is required",
	},
	ErrDefaultSubagentModelDoesNotExistOrIsDisabled: {
		zh: "默认子代理模型 %q 不存在或已停用",
		en: "Default subagent model %q does not exist or is disabled",
	},
	ErrDescriptionMustBe11024Characters: {
		zh: "description 长度必须是 1-1024 个字符",
		en: "description must be 1-1024 characters",
	},
	ErrDirectoryIsNotAMarketplaceMissing: {
		zh: "目录不是插件市场：缺少 %s/%s",
		en: "Directory is not a marketplace: missing %s/%s",
	},
	ErrDownloadDestinationPathIsEmpty: {
		zh: "下载目标路径为空",
		en: "Download destination path is empty",
	},
	ErrDownloadFailed: {
		zh: "下载失败: %w",
		en: "Download failed: %w",
	},
	ErrDownloadReturnedStatus: {
		zh: "下载返回状态码 %d",
		en: "Download returned status %d",
	},
	ErrDownloadUrlIsEmpty: {
		zh: "下载地址为空",
		en: "Download URL is empty",
	},
	ErrDownloadedFileExceedsBytes: {
		zh: "下载文件超过 %d 字节上限",
		en: "Downloaded file exceeds %d bytes",
	},
	ErrDuplicateModelName: {
		zh: "模型名称重复：%s",
		en: "Duplicate model name: %s",
	},
	ErrDuplicateTaskId: {
		zh: "任务 ID 重复：%s",
		en: "Duplicate task ID: %s",
	},
	ErrEnvironmentVariableMustBeKeyValueGot: {
		zh: "环境变量格式应为 KEY=VALUE，当前为 %q",
		en: "Environment variable must be KEY=VALUE, got %q",
	},
	ErrExceedsSingleFileOrTotalSizeLimit: {
		zh: "超过单文件或总量上限",
		en: "Exceeds single-file or total size limit",
	},
	ErrExecutionTimeMustBeLaterThanNow: {
		zh: "执行时刻必须晚于当前时间",
		en: "Execution time must be later than now",
	},
	ErrExternalSkillNameIsRequired: {
		zh: "外部技能名不能为空",
		en: "External skill name is required",
	},
	ErrExtractedSizeExceedsLimitMb: {
		zh: "解压总量超过上限 %dMB",
		en: "Extracted size exceeds limit %d MB",
	},
	ErrFailed: {
		zh: "%s 执行失败: %s",
		en: "%s failed: %s",
	},
	ErrFailedToBackUpOldDirectory: {
		zh: "备份旧目录失败: %w",
		en: "Failed to back up old directory: %w",
	},
	ErrFailedToBuildAnthropicMessage: {
		zh: "构造 Anthropic 消息失败：%w",
		en: "Failed to build Anthropic message: %w",
	},
	ErrFailedToBuildDownloadRequest: {
		zh: "构造下载请求失败: %w",
		en: "Failed to build download request: %w",
	},
	ErrFailedToBuildResponsesInput: {
		zh: "构造 Responses 输入失败：%w",
		en: "Failed to build Responses input: %w",
	},
	ErrFailedToBuildUpdateCheckRequest: {
		zh: "构造更新检查请求失败: %w",
		en: "Failed to build update check request: %w",
	},
	ErrFailedToCheckMemoryFile: {
		zh: "检查记忆文件失败：%w",
		en: "Failed to check memory file: %w",
	},
	ErrFailedToCheckPersonaFile: {
		zh: "检查人格文件失败：%w",
		en: "Failed to check persona file: %w",
	},
	ErrFailedToCleanNewDirectory: {
		zh: "清理新目录失败: %w",
		en: "Failed to clean new directory: %w",
	},
	ErrFailedToCleanOldBuiltInSkill: {
		zh: "清理旧内置技能 %q 失败: %w",
		en: "Failed to clean old built-in skill %q: %w",
	},
	ErrFailedToCloneGitRepository: {
		zh: "克隆 Git 仓库失败: %w",
		en: "Failed to clone Git repository: %w",
	},
	ErrFailedToCloseDownloadedFile: {
		zh: "关闭下载文件失败: %w",
		en: "Failed to close downloaded file: %w",
	},
	ErrFailedToConnectToPublicAddressOf: {
		zh: "连接 %q 的公网地址失败: %w",
		en: "Failed to connect to public address of %q: %w",
	},
	ErrFailedToConnectToSmtpServer: {
		zh: "连接 SMTP 服务器失败：%w",
		en: "Failed to connect to SMTP server: %w",
	},
	ErrFailedToCopyPluginFiles: {
		zh: "复制插件文件失败: %w",
		en: "Failed to copy plugin files: %w",
	},
	ErrFailedToCreateArchive: {
		zh: "生成压缩包失败：%w",
		en: "Failed to create archive: %w",
	},
	ErrFailedToCreateBackupDirectory: {
		zh: "创建备份目录失败：%w",
		en: "Failed to create backup directory: %w",
	},
	ErrFailedToCreateBackupFile: {
		zh: "创建备份文件失败：%w",
		en: "Failed to create backup file: %w",
	},
	ErrFailedToCreateDownloadDirectory: {
		zh: "创建下载目录失败: %w",
		en: "Failed to create download directory: %w",
	},
	ErrFailedToCreateDownloadTempFile: {
		zh: "创建下载临时文件失败: %w",
		en: "Failed to create download temp file: %w",
	},
	ErrFailedToCreateTempDirectory: {
		zh: "创建临时目录失败: %w",
		en: "Failed to create temp directory: %w",
	},
	ErrFailedToDeleteCommand: {
		zh: "删除命令 %q 失败: %w",
		en: "Failed to delete command %q: %w",
	},
	ErrFailedToDeleteFromSystemKeychain: {
		zh: "删除系统钥匙串失败: %s",
		en: "Failed to delete from system keychain: %s",
	},
	ErrFailedToDeleteOldCommand: {
		zh: "删除旧命令 %q 失败: %w",
		en: "Failed to delete old command %q: %w",
	},
	ErrFailedToExtract: {
		zh: "解压 %q 失败: %w",
		en: "Failed to extract %q: %w",
	},
	ErrFailedToGenerateProbeToken: {
		zh: "生成探测标识失败: %w",
		en: "Failed to generate probe token: %w",
	},
	ErrFailedToImportCronTasks: {
		zh: "导入定时任务失败：%w",
		en: "Failed to import cron tasks: %w",
	},
	ErrFailedToInstallPlugin: {
		zh: "安装插件失败: %w",
		en: "Failed to install plugin: %w",
	},
	ErrFailedToLoadConfigurationWritesAreBlockedToAvoidOverwritingItFixItAndRestart: {
		zh: "配置加载失败（%s），已阻止写盘以免覆盖原文件；请修复后重启应用",
		en: "Failed to load configuration (%s); writes are blocked to avoid overwriting it. Fix it and restart.",
	},
	ErrFailedToLoadSessionWritesAreBlockedToAvoidOverwritingTheFile: {
		zh: "会话 %s 加载失败，已阻止写盘以免覆盖原文件",
		en: "Failed to load session %s; writes are blocked to avoid overwriting the file",
	},
	ErrFailedToLoadTaskFileAddingTasksIsBlockedToAvoidOverwritingItFixItAndRestart: {
		zh: "任务文件加载失败（%s），已阻止新增以免覆盖原文件；请修复后重启",
		en: "Failed to load task file (%s); adding tasks is blocked to avoid overwriting it. Fix it and restart.",
	},
	ErrFailedToLoadTaskFileModificationsAreBlockedToAvoidOverwritingItFixItAndRestart: {
		zh: "任务文件加载失败（%s），已阻止修改以免覆盖原文件；请修复后重启",
		en: "Failed to load task file (%s); modifications are blocked to avoid overwriting it. Fix it and restart.",
	},
	ErrFailedToMoveDownloadedFile: {
		zh: "移动下载文件失败: %w",
		en: "Failed to move downloaded file: %w",
	},
	ErrFailedToMoveSkillDirectory: {
		zh: "移动技能目录失败: %w",
		en: "Failed to move skill directory: %w",
	},
	ErrFailedToOpenArchive: {
		zh: "打开压缩包失败: %w",
		en: "Failed to open archive: %w",
	},
	ErrFailedToOpenBackup: {
		zh: "打开备份失败：%w",
		en: "Failed to open backup: %w",
	},
	ErrFailedToOpenMailDataChannel: {
		zh: "打开邮件数据通道失败：%w",
		en: "Failed to open mail data channel: %w",
	},
	ErrFailedToParse: {
		zh: "解析 %q 失败: %w",
		en: "Failed to parse %q: %w",
	},
	ErrFailedToParseAnthropicResponse: {
		zh: "解析 anthropic 响应失败：%w",
		en: "Failed to parse Anthropic response: %w",
	},
	ErrFailedToParseAnthropicStreamEvent: {
		zh: "解析 anthropic 流事件失败：%w",
		en: "Failed to parse Anthropic stream event: %w",
	},
	ErrFailedToParseAnthropicStreamingToolArguments: {
		zh: "解析 Anthropic 流式工具参数失败：%w",
		en: "Failed to parse Anthropic streaming tool arguments: %w",
	},
	ErrFailedToParseBackupConfig: {
		zh: "备份配置解析失败：%w",
		en: "Failed to parse backup config: %w",
	},
	ErrFailedToParseFrontmatter: {
		zh: "解析 frontmatter: %w",
		en: "Failed to parse frontmatter: %w",
	},
	ErrFailedToParseGitUrl: {
		zh: "Git 地址解析失败: %w",
		en: "Failed to parse Git URL: %w",
	},
	ErrFailedToParseLocalMarketplaceDirectory: {
		zh: "解析本地市场目录失败: %w",
		en: "Failed to parse local marketplace directory: %w",
	},
	ErrFailedToParseMarketplaceManifest: {
		zh: "解析市场清单失败: %w",
		en: "Failed to parse marketplace manifest: %w",
	},
	ErrFailedToParseModelList: {
		zh: "解析模型列表失败：%w",
		en: "Failed to parse model list: %w",
	},
	ErrFailedToParseOauthSession: {
		zh: "OAuth 会话解析失败：%w",
		en: "Failed to parse OAuth session: %w",
	},
	ErrFailedToParsePluginManifest: {
		zh: "解析插件 manifest 失败: %w",
		en: "Failed to parse plugin manifest: %w",
	},
	ErrFailedToParsePluginRecords: {
		zh: "解析插件记录失败: %w",
		en: "Failed to parse plugin records: %w",
	},
	ErrFailedToParsePluginSource: {
		zh: "解析插件来源失败: %w",
		en: "Failed to parse plugin source: %w",
	},
	ErrFailedToParseResponsesCompletionEvent: {
		zh: "解析 responses 完成事件失败：%w",
		en: "Failed to parse Responses completion event: %w",
	},
	ErrFailedToParseResponsesResponse: {
		zh: "解析 responses 响应失败：%w",
		en: "Failed to parse Responses response: %w",
	},
	ErrFailedToParseResponsesStreamEvent: {
		zh: "解析 responses 流事件失败：%w",
		en: "Failed to parse Responses stream event: %w",
	},
	ErrFailedToParseUpdateInfo: {
		zh: "解析更新信息失败: %w",
		en: "Failed to parse update info: %w",
	},
	ErrFailedToRead: {
		zh: "读取 %q 失败: %w",
		en: "Failed to read %q: %w",
	},
	ErrFailedToReadBody: {
		zh: "读取正文失败: %w",
		en: "Failed to read body: %w",
	},
	ErrFailedToReadBuiltInSkill: {
		zh: "读取内置技能 %q 失败: %w",
		en: "Failed to read built-in skill %q: %w",
	},
	ErrFailedToReadBuiltInSkills: {
		zh: "读取内置技能失败: %w",
		en: "Failed to read built-in skills: %w",
	},
	ErrFailedToReadConfiguration: {
		zh: "读取配置失败：%w",
		en: "Failed to read configuration: %w",
	},
	ErrFailedToReadExistingModelKeysSaveAborted: {
		zh: "读取原有模型密钥失败，已中止保存：%w",
		en: "Failed to read existing model keys; save aborted: %w",
	},
	ErrFailedToReadFirstLine: {
		zh: "读取首行失败: %w",
		en: "Failed to read first line: %w",
	},
	ErrFailedToReadKeychainFile: {
		zh: "读取钥匙串文件失败: %w",
		en: "Failed to read keychain file: %w",
	},
	ErrFailedToReadMarketplaceManifest: {
		zh: "读取市场清单失败: %w",
		en: "Failed to read marketplace manifest: %w",
	},
	ErrFailedToReadPluginManifest: {
		zh: "读取插件 manifest 失败: %w",
		en: "Failed to read plugin manifest: %w",
	},
	ErrFailedToReadPluginRecords: {
		zh: "读取插件记录失败: %w",
		en: "Failed to read plugin records: %w",
	},
	ErrFailedToReadSession: {
		zh: "会话 %s 读取失败：%w",
		en: "Failed to read session %s: %w",
	},
	ErrFailedToReadSkillMd: {
		zh: "读取 SKILL.md 失败: %w",
		en: "Failed to read SKILL.md: %w",
	},
	ErrFailedToReadSkillsDirectory: {
		zh: "读取技能目录失败: %w",
		en: "Failed to read skills directory: %w",
	},
	ErrFailedToReadSystemKeychain: {
		zh: "读取系统钥匙串失败: %w",
		en: "Failed to read system keychain: %w",
	},
	ErrFailedToReadUpdateInfo: {
		zh: "读取更新信息失败: %w",
		en: "Failed to read update info: %w",
	},
	ErrFailedToRemoveMarketplaceCache: {
		zh: "删除市场缓存失败: %w",
		en: "Failed to remove marketplace cache: %w",
	},
	ErrFailedToRemoveMemoryFile: {
		zh: "移除记忆文件失败：%w",
		en: "Failed to remove memory file: %w",
	},
	ErrFailedToRemovePersonaFile: {
		zh: "移除人格文件失败：%w",
		en: "Failed to remove persona file: %w",
	},
	ErrFailedToRemovePluginDirectory: {
		zh: "移除插件目录失败: %w",
		en: "Failed to remove plugin directory: %w",
	},
	ErrFailedToReplaceBuiltInSkill: {
		zh: "替换内置技能 %q 失败: %w",
		en: "Failed to replace built-in skill %q: %w",
	},
	ErrFailedToReplaceDirectory: {
		zh: "替换目录失败: %w",
		en: "Failed to replace directory: %w",
	},
	ErrFailedToReplaceDirectoryRestoringOldDirectoryAlsoFailedBackupKeptAt: {
		zh: "替换目录失败: %w；恢复旧目录也失败（备份保留在 %s）: %v",
		en: "Failed to replace directory: %w; restoring old directory also failed (backup kept at %s): %v",
	},
	ErrFailedToRestoreOldDirectoryBackupKeptAt: {
		zh: "恢复旧目录失败（备份保留在 %s）: %w",
		en: "Failed to restore old directory (backup kept at %s): %w",
	},
	ErrFailedToSaveArchive: {
		zh: "保存压缩包失败：%w",
		en: "Failed to save archive: %w",
	},
	ErrFailedToSaveModelKey: {
		zh: "保存模型密钥失败：%w",
		en: "Failed to save model key: %w",
	},
	ErrFailedToSaveOauthToken: {
		zh: "保存 OAuth 令牌失败：%w",
		en: "Failed to save OAuth token: %w",
	},
	ErrFailedToSaveSessionFile: {
		zh: "保存会话文件失败：%w",
		en: "Failed to save session file: %w",
	},
	ErrFailedToSaveWorkspaceState: {
		zh: "保存工作区状态失败：%w",
		en: "Failed to save workspace state: %w",
	},
	ErrFailedToSerializeExtrabodyField: {
		zh: "序列化 ExtraBody 字段 %q 失败：%w",
		en: "Failed to serialize ExtraBody field %q: %w",
	},
	ErrFailedToSerializeKeychain: {
		zh: "序列化钥匙串失败: %w",
		en: "Failed to serialize keychain: %w",
	},
	ErrFailedToSerializeOauthSession: {
		zh: "序列化 OAuth 会话失败：%w",
		en: "Failed to serialize OAuth session: %w",
	},
	ErrFailedToSetDownloadedFilePermissions: {
		zh: "设置下载文件权限失败: %w",
		en: "Failed to set downloaded file permissions: %w",
	},
	ErrFailedToSetRecipient: {
		zh: "设置收件人失败：%w",
		en: "Failed to set recipient: %w",
	},
	ErrFailedToSetSender: {
		zh: "设置发件人失败：%w",
		en: "Failed to set sender: %w",
	},
	ErrFailedToStart: {
		zh: "%s 启动失败: %v",
		en: "Failed to start %s: %v",
	},
	ErrFailedToStartGitNetworkProxy: {
		zh: "启动 Git 网络代理失败: %w",
		en: "Failed to start Git network proxy: %w",
	},
	ErrFailedToStartOauthAuthorization: {
		zh: "初始化 OAuth 授权流程失败：%w",
		en: "Failed to start OAuth authorization: %w",
	},
	ErrFailedToStartOauthLocalCallbackListener: {
		zh: "启动 OAuth 本地回调监听失败：%w",
		en: "Failed to start OAuth local callback listener: %w",
	},
	ErrFailedToSubmitEmail: {
		zh: "提交邮件失败：%w",
		en: "Failed to submit email: %w",
	},
	ErrFailedToSyncDownloadedFile: {
		zh: "同步下载文件失败: %w",
		en: "Failed to sync downloaded file: %w",
	},
	ErrFailedToWrite: {
		zh: "写入 %q 失败: %w",
		en: "Failed to write %q: %w",
	},
	ErrFailedToWriteBackupFile: {
		zh: "写入备份文件失败：%w",
		en: "Failed to write backup file: %w",
	},
	ErrFailedToWriteCommand: {
		zh: "写入命令 %q 失败: %w",
		en: "Failed to write command %q: %w",
	},
	ErrFailedToWriteCronFile: {
		zh: "写入定时任务文件失败：%w",
		en: "Failed to write cron file: %w",
	},
	ErrFailedToWriteDownloadedFile: {
		zh: "写入下载文件失败: %w",
		en: "Failed to write downloaded file: %w",
	},
	ErrFailedToWriteEmail: {
		zh: "写入邮件失败：%w",
		en: "Failed to write email: %w",
	},
	ErrFailedToWriteKeychainFile: {
		zh: "写入钥匙串文件失败: %w",
		en: "Failed to write keychain file: %w",
	},
	ErrFailedToWriteSystemKeychain: {
		zh: "写入系统钥匙串失败: %s",
		en: "Failed to write system keychain: %s",
	},
	ErrFallbackModelDoesNotExistOrIsDisabled: {
		zh: "回退模型 %q 不存在或已停用",
		en: "Fallback model %q does not exist or is disabled",
	},
	ErrFileExceedsMbLimit: {
		zh: "文件超过 %dMB 上限",
		en: "File exceeds %d MB limit",
	},
	ErrFileExceedsTheMbSingleFileLimit: {
		zh: "文件 %q 超过单文件上限 %dMB",
		en: "File %q exceeds the %d MB single-file limit",
	},
	ErrFileInBackupIsTooLarge: {
		zh: "备份内文件过大：%s",
		en: "File in backup is too large: %s",
	},
	ErrFileKeychainHasNoConfiguredPath: {
		zh: "文件钥匙串未配置路径",
		en: "File keychain has no configured path",
	},
	ErrFirstLineMustBeADelimiter: {
		zh: "首行必须是 '---' 开头的分隔行",
		en: "First line must be a '---' delimiter",
	},
	ErrFrontmatterCannotBeEmpty: {
		zh: "frontmatter 不能为空",
		en: "frontmatter cannot be empty",
	},
	ErrFrontmatterIsMissingTheClosingDelimiter: {
		zh: "frontmatter 缺少闭合分隔符 ---",
		en: "frontmatter is missing the closing --- delimiter",
	},
	ErrFrontmatterMustContainANameField: {
		zh: "frontmatter 必须包含 name 字段",
		en: "frontmatter must contain a name field",
	},
	ErrGitExecutableNotFoundPleaseInstallGitFirst: {
		zh: "未找到 git 命令：请先安装 Git",
		en: "git executable not found: please install Git first",
	},
	ErrGitRepositoryUrlIsNotAllowed: {
		zh: "Git 仓库地址不允许: %w",
		en: "Git repository URL is not allowed: %w",
	},
	ErrGitSubdirSourceIsMissingPath: {
		zh: "git-subdir 来源缺少 path",
		en: "git-subdir source is missing path",
	},
	ErrGitUrlContainsIllegalControlCharacters: {
		zh: "Git 地址包含非法控制字符",
		en: "Git URL contains illegal control characters",
	},
	ErrGitUrlIsEmpty: {
		zh: "Git 地址为空",
		en: "Git URL is empty",
	},
	ErrGitUrlIsMissingAHost: {
		zh: "Git 地址缺少主机名：%q",
		en: "Git URL is missing a host: %q",
	},
	ErrGitUrlMustNotEmbedUsernamePasswordCredentials: {
		zh: "Git 地址不允许内嵌用户名/密码凭据",
		en: "Git URL must not embed username/password credentials",
	},
	ErrGitUrlProtocolIsNotAllowedOnlyHttpHttps: {
		zh: "Git 地址协议 %q 不允许（仅支持 http/https）",
		en: "Git URL protocol %q is not allowed (only http/https)",
	},
	ErrGithubReleaseIsMissingTagName: {
		zh: "GitHub release 缺少 tag_name",
		en: "GitHub release is missing tag_name",
	},
	ErrGithubSourceMustBeOwnerRepo: {
		zh: "GitHub 来源格式应为 owner/repo：%q",
		en: "GitHub source must be owner/repo: %q",
	},
	ErrHasNoResolutionResult: {
		zh: "%q 没有解析结果",
		en: "%q has no resolution result",
	},
	ErrHostNameIsEmpty: {
		zh: "主机名为空",
		en: "Host name is empty",
	},
	ErrHttpClientIsNil: {
		zh: "HTTP 客户端为空",
		en: "HTTP client is nil",
	},
	ErrHttpHeaderMustBeKeyValueGot: {
		zh: "HTTP 头格式应为 Key: Value，当前为 %q",
		en: "HTTP header must be Key: Value, got %q",
	},
	ErrImageAttachmentCannotBeADirectory: {
		zh: "图片附件不能是目录：%s",
		en: "Image attachment cannot be a directory: %s",
	},
	ErrImageCannotBeRead: {
		zh: "图片不可读取：%s",
		en: "Image cannot be read: %s",
	},
	ErrImageDoesNotMatchItsExtensionOrIsCorrupted: {
		zh: "图片 %s 内容与扩展名不符或已损坏",
		en: "Image %s does not match its extension or is corrupted",
	},
	ErrImageExceedsMb: {
		zh: "图片 %s 超过 %d MB",
		en: "Image %s exceeds %d MB",
	},
	ErrInvalidApprovalMode: {
		zh: "非法的审批模式：%q",
		en: "Invalid approval mode: %q",
	},
	ErrInvalidArgumentsForToolCallIdName: {
		zh: "工具调用 id=%q name=%q 的 arguments 无效：%w",
		en: "Invalid arguments for tool call id=%q name=%q: %w",
	},
	ErrInvalidBackupManifest: {
		zh: "备份清单无效",
		en: "Invalid backup manifest",
	},
	ErrInvalidCommandNameOnlyLowercaseLettersDigitsAndHyphens164CharsStartingAndEndingWithALetterOrDigit: {
		zh: "命令名称 %q 非法：仅允许小写字母、数字与连字符，长度 1-64，且首尾为字母或数字",
		en: "Invalid command name %q: only lowercase letters, digits and hyphens, 1-64 chars, starting and ending with a letter or digit",
	},
	ErrInvalidGitRef: {
		zh: "Git ref 非法：%q",
		en: "Invalid Git ref: %q",
	},
	ErrInvalidHeaderNameOrValue: {
		zh: "请求头名称或内容非法：%q",
		en: "Invalid header name or value: %q",
	},
	ErrInvalidMarketplaceName: {
		zh: "插件市场名 %q 非法: %w",
		en: "Invalid marketplace name %q: %w",
	},
	ErrInvalidMarketplaceName3: {
		zh: "市场名称非法: %w",
		en: "Invalid marketplace name: %w",
	},
	ErrInvalidMatcherRegex: {
		zh: "matcher 正则非法: %w",
		en: "Invalid matcher regex: %w",
	},
	ErrInvalidOauthAuthorizationUrl: {
		zh: "OAuth 授权地址非法：%w",
		en: "Invalid OAuth authorization URL: %w",
	},
	ErrInvalidOauthSecretId: {
		zh: "OAuth 密钥标识非法",
		en: "Invalid OAuth secret id",
	},
	ErrInvalidPluginName: {
		zh: "插件名 %q 非法: %w",
		en: "Invalid plugin name %q: %w",
	},
	ErrInvalidPluginName3: {
		zh: "插件名非法: %w",
		en: "Invalid plugin name: %w",
	},
	ErrInvalidPluginNameInMarketplace: {
		zh: "市场 %q 的插件名非法: %w",
		en: "Invalid plugin name in marketplace %q: %w",
	},
	ErrInvalidRemoteServerUrlMustBeHttpHttpsWithAHost: {
		zh: "远程服务器 URL 非法（需 http/https 且含主机名）：%q",
		en: "Invalid remote server URL (must be http/https with a host): %q",
	},
	ErrInvalidSessionId: {
		zh: "会话 ID 非法：%q",
		en: "Invalid session ID: %q",
	},
	ErrInvalidSha256Format: {
		zh: "期望的 SHA256 格式非法",
		en: "Invalid SHA256 format",
	},
	ErrInvalidSkillName: {
		zh: "技能名非法: %w",
		en: "Invalid skill name: %w",
	},
	ErrInvalidSourceDirectoryForPlugin: {
		zh: "插件 %q 的来源目录非法: %w",
		en: "Invalid source directory for plugin %q: %w",
	},
	ErrInvalidSubagentNameOnlyLowercaseLettersDigitsAndHyphens164Chars: {
		zh: "子代理名称 %q 非法：仅允许小写字母、数字与连字符，长度 1-64",
		en: "Invalid subagent name %q: only lowercase letters, digits and hyphens, 1-64 chars",
	},
	ErrInvalidSubdirectory: {
		zh: "子目录 %q 非法: %w",
		en: "Invalid subdirectory %q: %w",
	},
	ErrInvalidSubdirectoryInPlugin: {
		zh: "插件 %q 的子目录非法: %w",
		en: "Invalid subdirectory in plugin %q: %w",
	},
	ErrInvalidSubdirectoryPath: {
		zh: "子目录路径非法：%q",
		en: "Invalid subdirectory path: %q",
	},
	ErrInvalidTimezoneUseAnIanaNameSuchAsAsiaShanghai: {
		zh: "无效的时区 %q：请使用 IANA 时区名称（如 Asia/Shanghai）",
		en: "Invalid timezone %q: use an IANA name such as Asia/Shanghai",
	},
	ErrInvalidUpdateUrl: {
		zh: "更新地址非法: %w",
		en: "Invalid update URL: %w",
	},
	ErrKeepAtLeastOneModel: {
		zh: "至少保留一个模型",
		en: "Keep at least one model",
	},
	ErrKeychainFileIsCorruptedAndBackupFailed: {
		zh: "钥匙串文件已损坏且备份失败: %w",
		en: "Keychain file is corrupted and backup failed: %w",
	},
	ErrMalformedCommandFrontmatter: {
		zh: "命令 frontmatter 格式错误: %w",
		en: "Malformed command frontmatter: %w",
	},
	ErrMalformedFrontmatterClosingDelimiter: {
		zh: "frontmatter 闭合分隔符格式错误",
		en: "Malformed frontmatter closing delimiter",
	},
	ErrMalformedFrontmatterLine: {
		zh: "frontmatter 行格式错误: %q",
		en: "Malformed frontmatter line: %q",
	},
	ErrMarketplaceDirectoryMustNotOverlapPluginDataDirectory: {
		zh: "市场目录不能与插件数据目录重叠: %s",
		en: "Marketplace directory must not overlap plugin data directory: %s",
	},
	ErrMarketplaceDoesNotExist: {
		zh: "插件市场不存在：%s",
		en: "Marketplace does not exist: %s",
	},
	ErrMarketplaceHasDuplicatePlugins: {
		zh: "市场 %q 存在重复插件：%s",
		en: "Marketplace %q has duplicate plugins: %s",
	},
	ErrMarketplaceHasNoPluginEntries: {
		zh: "市场 %q 没有插件条目",
		en: "Marketplace %q has no plugin entries",
	},
	ErrMarketplaceNameMismatchRecordedManifest: {
		zh: "市场名称不一致：记录为 %q，清单为 %q",
		en: "Marketplace name mismatch: recorded %q, manifest %q",
	},
	ErrMarketplaceNameMismatchRecordedRemoteManifest: {
		zh: "市场名称不一致：记录为 %q，远端清单为 %q",
		en: "Marketplace name mismatch: recorded %q, remote manifest %q",
	},
	ErrMarketplacePluginHasAnInvalidSource: {
		zh: "市场 %q 的插件 %q 来源非法: %w",
		en: "Marketplace %q plugin %q has an invalid source: %w",
	},
	ErrMarketplaceSourceIsRequired: {
		zh: "市场来源不能为空",
		en: "Marketplace source is required",
	},
	ErrMarketplaceSourceMustBeALocalDirectoryOwnerRepoOrAnHttpSGitUrl: {
		zh: "市场来源只支持本地目录、owner/repo 或 http(s) Git 地址：%q",
		en: "Marketplace source must be a local directory, owner/repo, or an http(s) Git URL: %q",
	},
	ErrMcpServerDoesNotExist: {
		zh: "MCP 服务器不存在：%s",
		en: "MCP server does not exist: %s",
	},
	ErrMcpServerIsMissingAnOauthSecretId: {
		zh: "MCP 服务器 '%s' 缺少 OAuth 密钥标识",
		en: "MCP server '%s' is missing an OAuth secret id",
	},
	ErrMemoryExceedsKbCurrentlyKbShortenItBeforeSaving: {
		zh: "记忆超过 %d KB（当前 %d KB），请精简后再保存",
		en: "Memory exceeds %d KB (currently %d KB); shorten it before saving",
	},
	ErrMemoryFileIsNotARegularFile: {
		zh: "记忆文件不是普通文件: %s",
		en: "Memory file is not a regular file: %s",
	},
	ErrMessageCannotBeEmpty: {
		zh: "消息不能为空",
		en: "Message cannot be empty",
	},
	ErrMessageRecordIsMissingValidData: {
		zh: "消息记录缺少有效 data",
		en: "Message record is missing valid data",
	},
	ErrMissingClosingDelimiter: {
		zh: "缺少闭合分隔行 '---'",
		en: "Missing closing '---' delimiter",
	},
	ErrModelConcurrencyLimitCannotBeNegative: {
		zh: "模型 %s 的并发上限不能为负数",
		en: "Model %s concurrency limit cannot be negative",
	},
	ErrModelConfigurationInTheBackupIsInvalid: {
		zh: "备份中的模型配置无效：%w",
		en: "Model configuration in the backup is invalid: %w",
	},
	ErrModelContextWindowCannotBeNegative: {
		zh: "模型 %s 的上下文窗口不能为负数",
		en: "Model %s context window cannot be negative",
	},
	ErrModelFrequencyPenaltyMustBeANumberFrom2To2: {
		zh: "模型 %s 的 frequency_penalty 需为 -2~2 的数字",
		en: "Model %s frequency_penalty must be a number from -2 to 2",
	},
	ErrModelHasAnInvalidApiProtocol: {
		zh: "模型 %s 的 API 协议类型无效：%s",
		en: "Model %s has an invalid API protocol: %s",
	},
	ErrModelHasAnInvalidHeader: {
		zh: "模型 %s 的请求头 %q 非法",
		en: "Model %s has an invalid header %q",
	},
	ErrModelHasAnInvalidProxyUrl: {
		zh: "模型 %s 的代理地址无效：%s",
		en: "Model %s has an invalid proxy URL: %s",
	},
	ErrModelHasAnInvalidReasoningEffort: {
		zh: "模型 %s 的思考强度无效：%s",
		en: "Model %s has an invalid reasoning effort: %s",
	},
	ErrModelHasAnInvalidResponseFormat: {
		zh: "模型 %s 的 response_format 无效：%s",
		en: "Model %s has an invalid response_format: %s",
	},
	ErrModelHasAnInvalidToolChoice: {
		zh: "模型 %s 的 tool_choice 无效：%s",
		en: "Model %s has an invalid tool_choice: %s",
	},
	ErrModelIsDisabled: {
		zh: "模型 %q 已停用",
		en: "Model %q is disabled",
	},
	ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel: {
		zh: "当前模型 %q 已被停用，无法设为当前模型",
		en: "Model %q is disabled and cannot be set as the current model",
	},
	ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel3: {
		zh: "模型 %q 已停用，无法设为当前模型",
		en: "Model %q is disabled and cannot be set as the current model",
	},
	ErrModelIsMissingAnApiKey: {
		zh: "模型 %s 缺少 API Key",
		en: "Model %s is missing an API key",
	},
	ErrModelIsMissingAnApiKey3: {
		zh: "模型缺少 API Key",
		en: "Model is missing an API key",
	},
	ErrModelIsNotInTheConfiguredList: {
		zh: "模型 %q 不在配置列表中",
		en: "Model %q is not in the configured list",
	},
	ErrModelMaxTokensMustBeAPositiveInteger: {
		zh: "模型 %s 的 max_tokens 需为正整数",
		en: "Model %s max_tokens must be a positive integer",
	},
	ErrModelNameIsRequired: {
		zh: "模型名称不能为空",
		en: "Model name is required",
	},
	ErrModelPresencePenaltyMustBeANumberFrom2To2: {
		zh: "模型 %s 的 presence_penalty 需为 -2~2 的数字",
		en: "Model %s presence_penalty must be a number from -2 to 2",
	},
	ErrModelReasoningBudgetCannotBeNegative: {
		zh: "模型 %s 的推理预算不能为负数",
		en: "Model %s reasoning budget cannot be negative",
	},
	ErrModelTemperatureMustBeANumberFrom0To2: {
		zh: "模型 %s 的 temperature 需为 0-2 的数字",
		en: "Model %s temperature must be a number from 0 to 2",
	},
	ErrModelTimeoutMustBeBetween0And3600Seconds: {
		zh: "模型 %s 的超时秒数需在 0-3600 之间",
		en: "Model %s timeout must be between 0 and 3600 seconds",
	},
	ErrModelTopPMustBeANumberFrom0To1: {
		zh: "模型 %s 的 top_p 需为 0-1 的数字",
		en: "Model %s top_p must be a number from 0 to 1",
	},
	ErrNameIsRequired: {
		zh: "名称不能为空",
		en: "Name is required",
	},
	ErrNameIsReserved: {
		zh: "名称 %q 是保留名称",
		en: "Name %q is reserved",
	},
	ErrNameMayOnlyContainLowercaseLettersAZDigits09AndHyphens: {
		zh: "name 只能包含小写字母（a-z）、数字（0-9）与连字符",
		en: "name may only contain lowercase letters (a-z), digits (0-9) and hyphens",
	},
	ErrNameMustBe164Characters: {
		zh: "name 长度必须是 1-64 个字符",
		en: "name must be 1-64 characters",
	},
	ErrNameMustBeASinglePathSegment: {
		zh: "名称 %q 必须是单级路径名",
		en: "Name %q must be a single path segment",
	},
	ErrNameMustNotBeAHiddenDirectoryName: {
		zh: "名称 %q 不能是隐藏目录名",
		en: "Name %q must not be a hidden directory name",
	},
	ErrNameMustNotContainConsecutiveHyphens: {
		zh: "name 不能包含连续连字符",
		en: "name must not contain consecutive hyphens",
	},
	ErrNameMustNotContainPathSeparators: {
		zh: "名称 %q 不能包含路径分隔符",
		en: "Name %q must not contain path separators",
	},
	ErrNameMustNotHaveLeadingOrTrailingWhitespace: {
		zh: "名称 %q 不能包含首尾空白",
		en: "Name %q must not have leading or trailing whitespace",
	},
	ErrNameMustNotStartOrEndWithAHyphen: {
		zh: "name 不能以连字符开头或结尾",
		en: "name must not start or end with a hyphen",
	},
	ErrNoBackupPathSpecified: {
		zh: "未指定备份路径",
		en: "No backup path specified",
	},
	ErrNoExportPathSpecified: {
		zh: "未指定导出路径",
		en: "No export path specified",
	},
	ErrNoLogFilesAvailableToExport: {
		zh: "没有可导出的日志文件",
		en: "No log files available to export",
	},
	ErrNoLogFilesCouldBeExportedFoundAllReadsWritesFailedFirstError: {
		zh: "没有可导出的日志文件（共发现 %d 个，读取或写入均失败，首个原因：%v）",
		en: "No log files could be exported (%d found, all reads/writes failed; first error: %v)",
	},
	ErrNoQueuedMessages: {
		zh: "没有排队中的消息",
		en: "No queued messages",
	},
	ErrNoUpdateSourceConfiguredSetOneInSettings: {
		zh: "未配置更新源，请在设置中填写",
		en: "No update source configured; set one in Settings",
	},
	ErrNotADirectory: {
		zh: "不是目录：%s",
		en: "Not a directory: %s",
	},
	ErrNotAValidDesktopAgentBackupManifestJsonIsMissing: {
		zh: "不是有效的 desktop-agent 备份：缺少 manifest.json",
		en: "Not a valid desktop-agent backup: manifest.json is missing",
	},
	ErrOauthAndACustomAuthorizationHeaderCannotBothBeConfigured: {
		zh: "OAuth 认证与自定义 Authorization 请求头不能同时配置",
		en: "OAuth and a custom Authorization header cannot both be configured",
	},
	ErrOauthAuthorizationFailed: {
		zh: "OAuth 授权失败：%s",
		en: "OAuth authorization failed: %s",
	},
	ErrOauthAuthorizationFailed3: {
		zh: "OAuth 授权失败：%s（%s）",
		en: "OAuth authorization failed: %s (%s)",
	},
	ErrOauthAuthorizationUrlIsEmpty: {
		zh: "OAuth 授权地址为空",
		en: "OAuth authorization URL is empty",
	},
	ErrOauthAuthorizationUrlIsMissingTheStateParameter: {
		zh: "OAuth 授权地址缺少 state 参数",
		en: "OAuth authorization URL is missing the state parameter",
	},
	ErrOauthCallbackIsMissingTheAuthorizationCode: {
		zh: "OAuth 回调缺少授权码",
		en: "OAuth callback is missing the authorization code",
	},
	ErrOauthForMcpServerRequiresSecretStorageWhichIsUnavailable: {
		zh: "MCP 服务器 '%s' 的 OAuth 认证需要密钥存储，但当前不可用",
		en: "OAuth for MCP server '%s' requires secret storage, which is unavailable",
	},
	ErrOauthIsOnlySupportedForRemoteMcpServersSseHttp: {
		zh: "OAuth 认证仅支持远程 MCP 服务器（sse/http）",
		en: "OAuth is only supported for remote MCP servers (sse/http)",
	},
	ErrOauthSessionIsEmpty: {
		zh: "OAuth 会话为空",
		en: "OAuth session is empty",
	},
	ErrOauthSessionIsMissingTheTokenEndpoint: {
		zh: "OAuth 会话缺少 token endpoint",
		en: "OAuth session is missing the token endpoint",
	},
	ErrOneOffTaskIsMissingAnExecutionTime: {
		zh: "一次性任务 %s 缺少执行时刻",
		en: "One-off task %s is missing an execution time",
	},
	ErrOneOffTasksMustSpecifyAnExecutionTime: {
		zh: "一次性任务必须指定执行时刻",
		en: "One-off tasks must specify an execution time",
	},
	ErrOnlyHttpHttpsIsSupportedGot: {
		zh: "仅支持 http/https，收到 %q",
		en: "Only http/https is supported, got %q",
	},
	ErrOnlyImageAttachmentsAreSupported: {
		zh: "仅支持图片附件：%s",
		en: "Only image attachments are supported: %s",
	},
	ErrOriginalCommandDoesNotExist: {
		zh: "原命令 %q 不存在",
		en: "Original command %q does not exist",
	},
	ErrOriginalCommandNameIsInvalid: {
		zh: "原命令名称 %q 非法",
		en: "Original command name %q is invalid",
	},
	ErrOutsideWorkspaceApprovalModeIsRequired: {
		zh: "越过工作区的审批模式不能为空",
		en: "Outside-workspace approval mode is required",
	},
	ErrPersonaExceedsKbCurrentlyKbShortenItBeforeSaving: {
		zh: "人格设定超过 %d KB（当前 %d KB），请精简后再保存",
		en: "Persona exceeds %d KB (currently %d KB); shorten it before saving",
	},
	ErrPersonaFileIsNotARegularFile: {
		zh: "人格文件不是普通文件: %s",
		en: "Persona file is not a regular file: %s",
	},
	ErrPersonaSettingsAreNotInitialized: {
		zh: "人格设定未初始化",
		en: "Persona settings are not initialized",
	},
	ErrPluginComesFromMarketplaceNot: {
		zh: "插件 %q 来自市场 %q，不是 %q",
		en: "Plugin %q comes from marketplace %q, not %q",
	},
	ErrPluginContainsALinkRejected: {
		zh: "插件包含链接 %q，已拒绝",
		en: "Plugin contains a link %q; rejected",
	},
	ErrPluginContainsANonRegularFileRejected: {
		zh: "插件包含非常规文件 %q，已拒绝",
		en: "Plugin contains a non-regular file %q; rejected",
	},
	ErrPluginContainsNoValidSkillsInstallationRejected: {
		zh: "插件 %q 不包含任何有效技能，已拒绝安装",
		en: "Plugin %q contains no valid skills; installation rejected",
	},
	ErrPluginDirectoryDoesNotExist: {
		zh: "插件目录不存在: %w",
		en: "Plugin directory does not exist: %w",
	},
	ErrPluginDirectoryExistsButIsNotRegistered: {
		zh: "插件目录已存在但未登记：%s",
		en: "Plugin directory exists but is not registered: %s",
	},
	ErrPluginDoesNotExist: {
		zh: "插件不存在：%s",
		en: "Plugin does not exist: %s",
	},
	ErrPluginFileCountExceedsLimit: {
		zh: "插件文件数超过上限 %d",
		en: "Plugin file count exceeds limit %d",
	},
	ErrPluginIsAlreadyInstalledUseUpdate: {
		zh: "插件 %q 已安装，请使用更新",
		en: "Plugin %q is already installed; use Update",
	},
	ErrPluginManagerIsNotInitialized: {
		zh: "插件管理器未初始化",
		en: "Plugin manager is not initialized",
	},
	ErrPluginPathIsNotADirectory: {
		zh: "插件路径不是目录: %s",
		en: "Plugin path is not a directory: %s",
	},
	ErrPluginSizeExceedsLimitMb: {
		zh: "插件体积超过上限 %dMB",
		en: "Plugin size exceeds limit %d MB",
	},
	ErrPluginWasNotFoundInMarketplace: {
		zh: "插件市场 %q 中没有插件 %q",
		en: "Plugin %q was not found in marketplace %q",
	},
	ErrPluginWasNotInstalledFromAMarketplaceAndCannotBeUpdatedFromOne: {
		zh: "插件 %q 不是从插件市场安装的，无法从市场更新",
		en: "Plugin %q was not installed from a marketplace and cannot be updated from one",
	},
	ErrPortIsNotAllowed: {
		zh: "端口 %s 不允许",
		en: "Port %s is not allowed",
	},
	ErrProbeReadBackDoesNotMatchWhatWasWritten: {
		zh: "探测读取结果与写入不一致",
		en: "Probe read-back does not match what was written",
	},
	ErrProbeReadFailed: {
		zh: "探测读取失败: %w",
		en: "Probe read failed: %w",
	},
	ErrProbeWriteFailed: {
		zh: "探测写入失败: %w",
		en: "Probe write failed: %w",
	},
	ErrRecipientIsEmpty: {
		zh: "收件人为空",
		en: "Recipient is empty",
	},
	ErrRefusedToInstallAPluginIntoADirectoryThatContainsItsSource: {
		zh: "拒绝把插件安装到包含其来源的目录：%s",
		en: "Refused to install a plugin into a directory that contains its source: %s",
	},
	ErrRefusedToUpdateAPluginInADirectoryThatContainsItsSource: {
		zh: "拒绝把插件更新到包含其来源的目录：%s",
		en: "Refused to update a plugin in a directory that contains its source: %s",
	},
	ErrRelativePathSourceIsMissingPath: {
		zh: "相对路径来源缺少 path",
		en: "Relative-path source is missing path",
	},
	ErrResolvesToANonPublicAddressRejected: {
		zh: "%q 解析到非公网地址，已拒绝",
		en: "%q resolves to a non-public address; rejected",
	},
	ErrRestoringPluginDirectoryFailedBackupKeptAt: {
		zh: "%w；恢复插件目录失败（备份保留在 %s）: %v",
		en: "%w; restoring plugin directory failed (backup kept at %s): %v",
	},
	ErrSenderIsEmpty: {
		zh: "发件人为空",
		en: "Sender is empty",
	},
	ErrServerNameIsRequired: {
		zh: "服务器名称不能为空",
		en: "Server name is required",
	},
	ErrSessionDoesNotExist: {
		zh: "会话不存在",
		en: "Session does not exist",
	},
	ErrSessionIdIsRequired: {
		zh: "会话 ID 不能为空",
		en: "Session ID is required",
	},
	ErrSessionIsCorruptedWritesAreBlockedToAvoidOverwritingTheFile: {
		zh: "会话 %s 文件损坏，已阻止写盘以免覆盖原文件",
		en: "Session %s is corrupted; writes are blocked to avoid overwriting the file",
	},
	ErrSha256VerificationFailedExpectedGot: {
		zh: "SHA256 校验失败：期望 %s，实际 %s",
		en: "SHA256 verification failed: expected %s, got %s",
	},
	ErrShellArgumentsContainANewlineOrNulCannotRunSafelyUnderWindowsCmdExe: {
		zh: "shell 参数包含换行或 NUL 字符，Windows cmd.exe 下无法安全执行",
		en: "Shell arguments contain a newline or NUL; cannot run safely under Windows cmd.exe",
	},
	ErrShellArgumentsContainANulCharacterCannotExecute: {
		zh: "shell 参数包含 NUL 字符，无法执行",
		en: "Shell arguments contain a NUL character; cannot execute",
	},
	ErrShellArgumentsContainWindowsCmdExeExpandsVarAndItCannotBeEscapedSafelyUseNonShellModeOrPutTheVariableInCommand: {
		zh: "shell 参数包含 %%（Windows cmd.exe 会展开 %%VAR%% 且无法在参数中安全转义），请改用非 shell 模式或把变量写入 command",
		en: "Shell arguments contain %% (Windows cmd.exe expands %%VAR%% and it cannot be escaped safely); use non-shell mode or put the variable in command",
	},
	ErrShellCommandContainsANewlineOrNulCannotRunSafelyUnderWindowsCmdExe: {
		zh: "shell 命令包含换行或 NUL 字符，Windows cmd.exe 下无法安全执行",
		en: "Shell command contains a newline or NUL; cannot run safely under Windows cmd.exe",
	},
	ErrShellCommandContainsANulCharacterCannotExecute: {
		zh: "shell 命令包含 NUL 字符，无法执行",
		en: "Shell command contains a NUL character; cannot execute",
	},
	ErrSkillMdMustNotBeALinkOrNonRegularFile: {
		zh: "SKILL.md 不能是链接或非常规文件",
		en: "SKILL.md must not be a link or non-regular file",
	},
	ErrSkillMdMustNotBeALinkOrNonRegularFile3: {
		zh: "SKILL.md 不能是链接或非常规文件：%s",
		en: "SKILL.md must not be a link or non-regular file: %s",
	},
	ErrSkillMdMustNotGoThroughALink: {
		zh: "SKILL.md 不能经过链接",
		en: "SKILL.md must not go through a link",
	},
	ErrSkillMdNameDoesNotMatchArchiveDirectoryName: {
		zh: "SKILL.md 的 name（%s）与压缩包目录名（%s）不一致",
		en: "SKILL.md name (%s) does not match archive directory name (%s)",
	},
	ErrSkillMdNameDoesNotMatchDirectoryName: {
		zh: "SKILL.md 的 name（%s）与目录名（%s）不一致",
		en: "SKILL.md name (%s) does not match directory name (%s)",
	},
	ErrSkillMdValidationFailed: {
		zh: "SKILL.md 校验失败: %w",
		en: "SKILL.md validation failed: %w",
	},
	ErrSkillPathMustNotBeALinkOrNonDirectory: {
		zh: "技能路径不能是链接或非目录：%s",
		en: "Skill path must not be a link or non-directory: %s",
	},
	ErrSkillToEditDoesNotExist: {
		zh: "待编辑技能不存在：%s",
		en: "Skill to edit does not exist: %s",
	},
	ErrSkillsDirectoryMustNotBeALinkOrANonDirectory: {
		zh: "技能目录不能是链接或非目录",
		en: "Skills directory must not be a link or a non-directory",
	},
	ErrSkillsDirectoryMustNotBeALinkOrNonDirectory: {
		zh: "skills 目录不能是链接或非目录",
		en: "skills directory must not be a link or non-directory",
	},
	ErrSkillsDirectoryMustNotGoThroughALink: {
		zh: "技能目录不能经过链接：%s",
		en: "Skills directory must not go through a link: %s",
	},
	ErrSkillsProvidedByAPluginCannotBeDeleted: {
		zh: "插件提供的技能不可删除：%s",
		en: "Skills provided by a plugin cannot be deleted: %s",
	},
	ErrSkillsProvidedByAPluginCannotBeEdited: {
		zh: "插件提供的技能不可编辑：%s",
		en: "Skills provided by a plugin cannot be edited: %s",
	},
	ErrSmtpAuthenticationFailed: {
		zh: "SMTP 认证失败：%w",
		en: "SMTP authentication failed: %w",
	},
	ErrSmtpIsIncompleteServerPortAccountAndPasswordAreRequired: {
		zh: "SMTP 未配置完整（需填写服务器、端口、账号和密码）",
		en: "SMTP is incomplete (server, port, account and password are required)",
	},
	ErrSourceIsMissingUrl: {
		zh: "%s 来源缺少 url",
		en: "%s source is missing url",
	},
	ErrStarttlsUpgradeFailed: {
		zh: "STARTTLS 升级失败：%w",
		en: "STARTTLS upgrade failed: %w",
	},
	ErrStdioModeRequiresACommand: {
		zh: "stdio 模式需要填写命令",
		en: "stdio mode requires a command",
	},
	ErrSubagentDescriptionExceedsTheCharacterLimit: {
		zh: "子代理 %q 的描述超过 %d 字上限",
		en: "Subagent %q description exceeds the %d character limit",
	},
	ErrSubagentDoesNotExist: {
		zh: "子代理不存在：%s",
		en: "Subagent does not exist: %s",
	},
	ErrSubagentHasAnInvalidSkillEntry: {
		zh: "子代理 %q 的可用技能项 %q 非法",
		en: "Subagent %q has an invalid skill entry %q",
	},
	ErrSubagentHasAnInvalidToolEntry: {
		zh: "子代理 %q 的可用工具项 %q 非法",
		en: "Subagent %q has an invalid tool entry %q",
	},
	ErrSubagentMaxTurnsIsInvalidMustBeBetween1And0UsesTheDefaultTurns: {
		zh: "子代理 %q 的轮次上限 %d 非法：需在 1-%d 之间（0 表示使用默认 %d 轮）",
		en: "Subagent %q max turns %d is invalid: must be between 1 and %d (0 uses the default %d turns)",
	},
	ErrSubagentMcpServersDoNotAcceptWildcardPickSpecificServers: {
		zh: "子代理 %q 的 MCP 服务器不支持通配符 *，请显式选择具体服务器",
		en: "Subagent %q MCP servers do not accept wildcard *, pick specific servers",
	},
	ErrSubagentNameIsRequired: {
		zh: "子代理名称不能为空",
		en: "Subagent name is required",
	},
	ErrSubagentNameIsReservedForTheBuiltInDefaultSubagentChooseAnotherName: {
		zh: "子代理名称 %q 为内置默认子代理保留，请换一个名称",
		en: "Subagent name %q is reserved for the built-in default subagent; choose another name",
	},
	ErrSubagentPromptExceedsThe64KbLimit: {
		zh: "子代理 %q 的提示正文超过 64KB 上限",
		en: "Subagent %q prompt exceeds the 64 KB limit",
	},
	ErrSubdirectoryDoesNotExist: {
		zh: "子目录不存在：%s",
		en: "Subdirectory does not exist: %s",
	},
	ErrSystemKeychainIsNotSupportedOnPlatform: {
		zh: "当前平台 %s 不支持系统钥匙串",
		en: "System keychain is not supported on platform %s",
	},
	ErrTaskFileIsInDegradedStateRepairItAndRestart: {
		zh: "任务文件处于降级状态，请先修复后重启",
		en: "Task file is in degraded state; repair it and restart",
	},
	ErrTaskHasAnInvalidCronExpression: {
		zh: "任务 %s 的 cron 表达式非法：%w",
		en: "Task %s has an invalid cron expression: %w",
	},
	ErrTaskHasInvalidStatus: {
		zh: "任务 %s 的状态 %q 非法",
		en: "Task %s has invalid status %q",
	},
	ErrTaskHasInvalidType: {
		zh: "任务 %s 的类型 %q 非法",
		en: "Task %s has invalid type %q",
	},
	ErrTaskIdIsRequired: {
		zh: "任务 ID 不能为空",
		en: "Task ID is required",
	},
	ErrTaskPromptCannotBeEmpty: {
		zh: "任务 %s 的提示不能为空",
		en: "Task %s prompt cannot be empty",
	},
	ErrTheAppIsShuttingDownCannotInsertAMessage: {
		zh: "应用正在关闭，无法插入消息",
		en: "The app is shutting down; cannot insert a message",
	},
	ErrTheCurrentAgentDoesNotSupportSendingQueuedMessagesImmediately: {
		zh: "当前代理不支持立即发送排队消息",
		en: "The current agent does not support sending queued messages immediately",
	},
	ErrTheCurrentTurnIsStopping: {
		zh: "当前回合正在停止",
		en: "The current turn is stopping",
	},
	ErrTheCurrentTurnIsWrappingUpPleaseSendAgainLater: {
		zh: "当前回合正在收尾，请稍后再发送",
		en: "The current turn is wrapping up; please send again later",
	},
	ErrTheDefaultSubagentNameIsFixedToAndCannotBeChanged: {
		zh: "默认子代理名称固定为 %q，不可修改",
		en: "The default subagent name is fixed to %q and cannot be changed",
	},
	ErrThePreviousTurnIsStillRunningOrTheAppIsShuttingDownPleaseTryAgainLater: {
		zh: "上一回合尚未结束或应用正在关闭，请稍后再发送",
		en: "The previous turn is still running or the app is shutting down; please try again later",
	},
	ErrTheQueuedMessageHasAlreadyTakenEffectNoNeedToSendNow: {
		zh: "排队消息已生效，无需立即发送",
		en: "The queued message has already taken effect; no need to send now",
	},
	ErrThereIsNoTurnInProgress: {
		zh: "当前没有进行中的回合",
		en: "There is no turn in progress",
	},
	ErrThisSessionHasNoTurnsToExport: {
		zh: "该会话没有可导出的回合",
		en: "This session has no turns to export",
	},
	ErrTimeoutSecondsCannotBeNegative: {
		zh: "超时秒数不能为负",
		en: "Timeout seconds cannot be negative",
	},
	ErrTooManyRedirectsMoreThan: {
		zh: "重定向超过 %d 跳",
		en: "Too many redirects (more than %d)",
	},
	ErrToolNameIsRequired: {
		zh: "工具名不能为空",
		en: "Tool name is required",
	},
	ErrTotalImageAttachmentSizeExceedsMb: {
		zh: "图片附件总大小超过 %d MB",
		en: "Total image attachment size exceeds %d MB",
	},
	ErrTurnRecordIsMissingData: {
		zh: "回合记录缺少 data",
		en: "Turn record is missing data",
	},
	ErrUnknownEventSupportedUserpromptsubmitPretoolusePosttooluseStopSessionstartSessionendPrecompactSubagentstop: {
		zh: "未知事件 %q（支持 UserPromptSubmit / PreToolUse / PostToolUse / Stop / SessionStart / SessionEnd / PreCompact / SubagentStop）",
		en: "Unknown event %q (supported: UserPromptSubmit / PreToolUse / PostToolUse / Stop / SessionStart / SessionEnd / PreCompact / SubagentStop)",
	},
	ErrUnknownFailurePolicySupportedBlockAllow: {
		zh: "未知失败策略 %q（支持 block / allow）",
		en: "Unknown failure policy %q (supported: block / allow)",
	},
	ErrUnknownRecordType: {
		zh: "未知记录类型 %q",
		en: "Unknown record type %q",
	},
	ErrUnknownTaskType: {
		zh: "未知任务类型 %q",
		en: "Unknown task type %q",
	},
	ErrUnrecognizedUpdateInfoMissingTagNameOrVersion: {
		zh: "无法识别的更新信息格式：缺少 tag_name 或 version",
		en: "Unrecognized update info: missing tag_name or version",
	},
	ErrUnsupportedMcpAuthType: {
		zh: "不支持的 MCP 认证方式：%q",
		en: "Unsupported MCP auth type: %q",
	},
	ErrUnsupportedMcpTransport: {
		zh: "不支持的 MCP 传输类型：%q",
		en: "Unsupported MCP transport: %q",
	},
	ErrUnsupportedPluginSourceType: {
		zh: "不支持的插件来源类型：%q",
		en: "Unsupported plugin source type: %q",
	},
	ErrUpdateInfoExceedsBytes: {
		zh: "更新信息超过 %d 字节上限",
		en: "Update info exceeds %d bytes",
	},
	ErrUpdateSourceMustBeAnHttpHttpsUrl: {
		zh: "更新源需为 http/https 地址",
		en: "Update source must be an http/https URL",
	},
	ErrUpdateSourceRequestFailed: {
		zh: "请求更新源失败: %w",
		en: "Update source request failed: %w",
	},
	ErrUpdateSourceReturnedStatus: {
		zh: "更新源返回状态码 %d",
		en: "Update source returned status %d",
	},
	ErrUpdateSourceUrlIsEmpty: {
		zh: "更新源地址为空",
		en: "Update source URL is empty",
	},
	ErrUrlIsEmpty: {
		zh: "URL 为空",
		en: "URL is empty",
	},
	ErrUrlIsMissingAHost: {
		zh: "URL 缺少主机名",
		en: "URL is missing a host",
	},
	ErrUrlMustNotContainAUsernamePassword: {
		zh: "URL 不允许带用户名密码",
		en: "URL must not contain a username/password",
	},
	ErrUtilityModelDoesNotExistOrIsDisabled: {
		zh: "辅助模型 %q 不存在或已停用",
		en: "Utility model %q does not exist or is disabled",
	},
	ErrWebFetchCannotParseUrl: {
		zh: "web_fetch: URL 无法解析: %w",
		en: "web_fetch: cannot parse URL: %w",
	},
	ErrWebFetchFailedToReadResponse: {
		zh: "web_fetch: 读取响应失败: %w",
		en: "web_fetch: failed to read response: %w",
	},
	ErrWebFetchRequestFailed: {
		zh: "web_fetch: 请求失败: %w",
		en: "web_fetch: request failed: %w",
	},
	ErrWebFetchUnsupportedContentType: {
		zh: "web_fetch: 不支持的内容类型 %q",
		en: "web_fetch: unsupported content type %q",
	},
	ErrWebFetchUrlIsRequired: {
		zh: "web_fetch: url 不能为空",
		en: "web_fetch: url is required",
	},
	ErrWebSearchBraveApiKeyIsNotConfigured: {
		zh: "web_search: 未配置 Brave API Key",
		en: "web_search: Brave API Key is not configured",
	},
	ErrWebSearchFailedToParseBraveResponse: {
		zh: "web_search: 解析 Brave 响应失败: %w",
		en: "web_search: failed to parse Brave response: %w",
	},
	ErrWebSearchFailedToParseDuckduckgoPage: {
		zh: "web_search: 解析 DuckDuckGo 页面失败: %w",
		en: "web_search: failed to parse DuckDuckGo page: %w",
	},
	ErrWebSearchFailedToParseTavilyResponse: {
		zh: "web_search: 解析 Tavily 响应失败: %w",
		en: "web_search: failed to parse Tavily response: %w",
	},
	ErrWebSearchFailedToReadResponse: {
		zh: "web_search: 读取响应失败: %w",
		en: "web_search: failed to read response: %w",
	},
	ErrWebSearchInvalidEndpointUrl: {
		zh: "web_search: 端点地址非法: %w",
		en: "web_search: invalid endpoint URL: %w",
	},
	ErrWebSearchQueryIsRequired: {
		zh: "web_search: query 不能为空",
		en: "web_search: query is required",
	},
	ErrWebSearchRequestFailed: {
		zh: "web_search: 请求失败: %w",
		en: "web_search: request failed: %w",
	},
	ErrWebSearchTavilyApiKeyIsNotConfigured: {
		zh: "web_search: 未配置 Tavily API Key",
		en: "web_search: Tavily API Key is not configured",
	},
	ErrWorkspaceDirectoryIsRequired: {
		zh: "工作区目录不能为空",
		en: "Workspace directory is required",
	},
	ErrWorkspaceIsNotInitialized: {
		zh: "工作区未初始化",
		en: "Workspace is not initialized",
	},
	ErrWorkspaceMustNotBeInsideOrContainTheDataDirectory: {
		zh: "工作区不能位于数据目录内，也不能包含数据目录：%s",
		en: "Workspace must not be inside or contain the data directory: %s",
	},
}

// catalogCodes 列出全部已登记错误码，供测试校验 catalog 无遗漏。
var catalogCodes = []Code{
	ErrACronJobIsRunningCannotImportABackupNow,
	ErrACronJobIsRunningCannotSwitchWorkspaceNow,
	ErrAQueuedMessageIsAlreadyWaitingToBeSent,
	ErrASkillWithTheSameNameAlreadyExists,
	ErrATurnIsRunningCannotSwitchWorkspaceNow,
	ErrATurnIsRunningWaitForItToFinishBeforeImportingABackup,
	ErrATurnOrCronJobIsRunningCannotSwitchWorkspaceNow,
	ErrAccountIsRequired,
	ErrAddressContainsAnIllegalNewline,
	ErrAgentIsNotInitialized,
	ErrApiResponseExceedsTheSizeLimit,
	ErrApiStreamingResponseExceedsTheSizeLimit,
	ErrApprovalTargetIsRequired,
	ErrArchiveContainsAnIllegalPath,
	ErrArchiveContainsMultipleTopLevelEntriesOrLooseFilesOnlyASingleSkillCanBeImported,
	ErrArchiveDoesNotContainSkillMd,
	ErrArchiveFileCountExceedsLimit,
	ErrArchiveIsEmpty,
	ErrArgumentsAreNotAValidJsonObject,
	ErrArgumentsMustBeAJsonObjectNotNull,
	ErrAskUserAtMostOptions,
	ErrAskUserDuplicateOption,
	ErrAskUserOptionExceedsCharacters,
	ErrAskUserOptionsCannotBeEmpty,
	ErrAskUserQuestionCannotExceedCharacters,
	ErrAskUserQuestionIsRequired,
	ErrAtMostImageAttachments,
	ErrBackupConfigIsNotValidJson,
	ErrBackupContainsAnIllegalPath,
	ErrBackupFileCountExceedsLimit,
	ErrBackupTotalSizeExceedsTheLimit,
	ErrBuiltInSkillCannotBeDeleted,
	ErrBuiltInSkillCannotBeEdited,
	ErrBuiltInSkillDirectoryDoesNotMatchFrontmatterName,
	ErrBuiltInSkillHasAnInvalidSkillMd,
	ErrBuiltInSkillIsMissingSkillMd,
	ErrCannotAccessDirectory,
	ErrCannotOpenABrowserForOauthAuthorizationOfMcpServerOpeningLinksIsNotSupportedHere,
	ErrCannotParseTimeUse202611252200OrRfc3339,
	ErrCommandContentExceedsMbLimit,
	ErrCommandDirectoryIsNotInitialized,
	ErrCommandDoesNotExist,
	ErrCommandFilesMustStartWithYamlFrontmatter,
	ErrCommandIsRequired,
	ErrCommandNameIsInvalid,
	ErrCompatibilityCannotExceed500Characters,
	ErrConfigFileTopLevelMustBeAJsonObject,
	ErrConfigurationFailedToLoadWritesAreBlocked,
	ErrConfigurationIsNotInitialized,
	ErrCronDefinitionsAreNotAValidJsonArray,
	ErrCronDefinitionsInTheBackupAreInvalidNothingWasImported,
	ErrCronSchedulerIsNotInitialized,
	ErrCurrentModelIsNotInTheList,
	ErrDefaultApprovalModeIsRequired,
	ErrDefaultSubagentModelDoesNotExistOrIsDisabled,
	ErrDescriptionMustBe11024Characters,
	ErrDirectoryIsNotAMarketplaceMissing,
	ErrDownloadDestinationPathIsEmpty,
	ErrDownloadFailed,
	ErrDownloadReturnedStatus,
	ErrDownloadUrlIsEmpty,
	ErrDownloadedFileExceedsBytes,
	ErrDuplicateModelName,
	ErrDuplicateTaskId,
	ErrEnvironmentVariableMustBeKeyValueGot,
	ErrExceedsSingleFileOrTotalSizeLimit,
	ErrExecutionTimeMustBeLaterThanNow,
	ErrExternalSkillNameIsRequired,
	ErrExtractedSizeExceedsLimitMb,
	ErrFailed,
	ErrFailedToBackUpOldDirectory,
	ErrFailedToBuildAnthropicMessage,
	ErrFailedToBuildDownloadRequest,
	ErrFailedToBuildResponsesInput,
	ErrFailedToBuildUpdateCheckRequest,
	ErrFailedToCheckMemoryFile,
	ErrFailedToCheckPersonaFile,
	ErrFailedToCleanNewDirectory,
	ErrFailedToCleanOldBuiltInSkill,
	ErrFailedToCloneGitRepository,
	ErrFailedToCloseDownloadedFile,
	ErrFailedToConnectToPublicAddressOf,
	ErrFailedToConnectToSmtpServer,
	ErrFailedToCopyPluginFiles,
	ErrFailedToCreateArchive,
	ErrFailedToCreateBackupDirectory,
	ErrFailedToCreateBackupFile,
	ErrFailedToCreateDownloadDirectory,
	ErrFailedToCreateDownloadTempFile,
	ErrFailedToCreateTempDirectory,
	ErrFailedToDeleteCommand,
	ErrFailedToDeleteFromSystemKeychain,
	ErrFailedToDeleteOldCommand,
	ErrFailedToExtract,
	ErrFailedToGenerateProbeToken,
	ErrFailedToImportCronTasks,
	ErrFailedToInstallPlugin,
	ErrFailedToLoadConfigurationWritesAreBlockedToAvoidOverwritingItFixItAndRestart,
	ErrFailedToLoadSessionWritesAreBlockedToAvoidOverwritingTheFile,
	ErrFailedToLoadTaskFileAddingTasksIsBlockedToAvoidOverwritingItFixItAndRestart,
	ErrFailedToLoadTaskFileModificationsAreBlockedToAvoidOverwritingItFixItAndRestart,
	ErrFailedToMoveDownloadedFile,
	ErrFailedToMoveSkillDirectory,
	ErrFailedToOpenArchive,
	ErrFailedToOpenBackup,
	ErrFailedToOpenMailDataChannel,
	ErrFailedToParse,
	ErrFailedToParseAnthropicResponse,
	ErrFailedToParseAnthropicStreamEvent,
	ErrFailedToParseAnthropicStreamingToolArguments,
	ErrFailedToParseBackupConfig,
	ErrFailedToParseFrontmatter,
	ErrFailedToParseGitUrl,
	ErrFailedToParseLocalMarketplaceDirectory,
	ErrFailedToParseMarketplaceManifest,
	ErrFailedToParseModelList,
	ErrFailedToParseOauthSession,
	ErrFailedToParsePluginManifest,
	ErrFailedToParsePluginRecords,
	ErrFailedToParsePluginSource,
	ErrFailedToParseResponsesCompletionEvent,
	ErrFailedToParseResponsesResponse,
	ErrFailedToParseResponsesStreamEvent,
	ErrFailedToParseUpdateInfo,
	ErrFailedToRead,
	ErrFailedToReadBody,
	ErrFailedToReadBuiltInSkill,
	ErrFailedToReadBuiltInSkills,
	ErrFailedToReadConfiguration,
	ErrFailedToReadExistingModelKeysSaveAborted,
	ErrFailedToReadFirstLine,
	ErrFailedToReadKeychainFile,
	ErrFailedToReadMarketplaceManifest,
	ErrFailedToReadPluginManifest,
	ErrFailedToReadPluginRecords,
	ErrFailedToReadSession,
	ErrFailedToReadSkillMd,
	ErrFailedToReadSkillsDirectory,
	ErrFailedToReadSystemKeychain,
	ErrFailedToReadUpdateInfo,
	ErrFailedToRemoveMarketplaceCache,
	ErrFailedToRemoveMemoryFile,
	ErrFailedToRemovePersonaFile,
	ErrFailedToRemovePluginDirectory,
	ErrFailedToReplaceBuiltInSkill,
	ErrFailedToReplaceDirectory,
	ErrFailedToReplaceDirectoryRestoringOldDirectoryAlsoFailedBackupKeptAt,
	ErrFailedToRestoreOldDirectoryBackupKeptAt,
	ErrFailedToSaveArchive,
	ErrFailedToSaveModelKey,
	ErrFailedToSaveOauthToken,
	ErrFailedToSaveSessionFile,
	ErrFailedToSaveWorkspaceState,
	ErrFailedToSerializeExtrabodyField,
	ErrFailedToSerializeKeychain,
	ErrFailedToSerializeOauthSession,
	ErrFailedToSetDownloadedFilePermissions,
	ErrFailedToSetRecipient,
	ErrFailedToSetSender,
	ErrFailedToStart,
	ErrFailedToStartGitNetworkProxy,
	ErrFailedToStartOauthAuthorization,
	ErrFailedToStartOauthLocalCallbackListener,
	ErrFailedToSubmitEmail,
	ErrFailedToSyncDownloadedFile,
	ErrFailedToWrite,
	ErrFailedToWriteBackupFile,
	ErrFailedToWriteCommand,
	ErrFailedToWriteCronFile,
	ErrFailedToWriteDownloadedFile,
	ErrFailedToWriteEmail,
	ErrFailedToWriteKeychainFile,
	ErrFailedToWriteSystemKeychain,
	ErrFallbackModelDoesNotExistOrIsDisabled,
	ErrFileExceedsMbLimit,
	ErrFileExceedsTheMbSingleFileLimit,
	ErrFileInBackupIsTooLarge,
	ErrFileKeychainHasNoConfiguredPath,
	ErrFirstLineMustBeADelimiter,
	ErrFrontmatterCannotBeEmpty,
	ErrFrontmatterIsMissingTheClosingDelimiter,
	ErrFrontmatterMustContainANameField,
	ErrGitExecutableNotFoundPleaseInstallGitFirst,
	ErrGitRepositoryUrlIsNotAllowed,
	ErrGitSubdirSourceIsMissingPath,
	ErrGitUrlContainsIllegalControlCharacters,
	ErrGitUrlIsEmpty,
	ErrGitUrlIsMissingAHost,
	ErrGitUrlMustNotEmbedUsernamePasswordCredentials,
	ErrGitUrlProtocolIsNotAllowedOnlyHttpHttps,
	ErrGithubReleaseIsMissingTagName,
	ErrGithubSourceMustBeOwnerRepo,
	ErrHasNoResolutionResult,
	ErrHostNameIsEmpty,
	ErrHttpClientIsNil,
	ErrHttpHeaderMustBeKeyValueGot,
	ErrImageAttachmentCannotBeADirectory,
	ErrImageCannotBeRead,
	ErrImageDoesNotMatchItsExtensionOrIsCorrupted,
	ErrImageExceedsMb,
	ErrInvalidApprovalMode,
	ErrInvalidArgumentsForToolCallIdName,
	ErrInvalidBackupManifest,
	ErrInvalidCommandNameOnlyLowercaseLettersDigitsAndHyphens164CharsStartingAndEndingWithALetterOrDigit,
	ErrInvalidGitRef,
	ErrInvalidHeaderNameOrValue,
	ErrInvalidMarketplaceName,
	ErrInvalidMarketplaceName3,
	ErrInvalidMatcherRegex,
	ErrInvalidOauthAuthorizationUrl,
	ErrInvalidOauthSecretId,
	ErrInvalidPluginName,
	ErrInvalidPluginName3,
	ErrInvalidPluginNameInMarketplace,
	ErrInvalidRemoteServerUrlMustBeHttpHttpsWithAHost,
	ErrInvalidSessionId,
	ErrInvalidSha256Format,
	ErrInvalidSkillName,
	ErrInvalidSourceDirectoryForPlugin,
	ErrInvalidSubagentNameOnlyLowercaseLettersDigitsAndHyphens164Chars,
	ErrInvalidSubdirectory,
	ErrInvalidSubdirectoryInPlugin,
	ErrInvalidSubdirectoryPath,
	ErrInvalidTimezoneUseAnIanaNameSuchAsAsiaShanghai,
	ErrInvalidUpdateUrl,
	ErrKeepAtLeastOneModel,
	ErrKeychainFileIsCorruptedAndBackupFailed,
	ErrMalformedCommandFrontmatter,
	ErrMalformedFrontmatterClosingDelimiter,
	ErrMalformedFrontmatterLine,
	ErrMarketplaceDirectoryMustNotOverlapPluginDataDirectory,
	ErrMarketplaceDoesNotExist,
	ErrMarketplaceHasDuplicatePlugins,
	ErrMarketplaceHasNoPluginEntries,
	ErrMarketplaceNameMismatchRecordedManifest,
	ErrMarketplaceNameMismatchRecordedRemoteManifest,
	ErrMarketplacePluginHasAnInvalidSource,
	ErrMarketplaceSourceIsRequired,
	ErrMarketplaceSourceMustBeALocalDirectoryOwnerRepoOrAnHttpSGitUrl,
	ErrMcpServerDoesNotExist,
	ErrMcpServerIsMissingAnOauthSecretId,
	ErrMemoryExceedsKbCurrentlyKbShortenItBeforeSaving,
	ErrMemoryFileIsNotARegularFile,
	ErrMessageCannotBeEmpty,
	ErrMessageRecordIsMissingValidData,
	ErrMissingClosingDelimiter,
	ErrModelConcurrencyLimitCannotBeNegative,
	ErrModelConfigurationInTheBackupIsInvalid,
	ErrModelContextWindowCannotBeNegative,
	ErrModelFrequencyPenaltyMustBeANumberFrom2To2,
	ErrModelHasAnInvalidApiProtocol,
	ErrModelHasAnInvalidHeader,
	ErrModelHasAnInvalidProxyUrl,
	ErrModelHasAnInvalidReasoningEffort,
	ErrModelHasAnInvalidResponseFormat,
	ErrModelHasAnInvalidToolChoice,
	ErrModelIsDisabled,
	ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel,
	ErrModelIsDisabledAndCannotBeSetAsTheCurrentModel3,
	ErrModelIsMissingAnApiKey,
	ErrModelIsMissingAnApiKey3,
	ErrModelIsNotInTheConfiguredList,
	ErrModelMaxTokensMustBeAPositiveInteger,
	ErrModelNameIsRequired,
	ErrModelPresencePenaltyMustBeANumberFrom2To2,
	ErrModelReasoningBudgetCannotBeNegative,
	ErrModelTemperatureMustBeANumberFrom0To2,
	ErrModelTimeoutMustBeBetween0And3600Seconds,
	ErrModelTopPMustBeANumberFrom0To1,
	ErrNameIsRequired,
	ErrNameIsReserved,
	ErrNameMayOnlyContainLowercaseLettersAZDigits09AndHyphens,
	ErrNameMustBe164Characters,
	ErrNameMustBeASinglePathSegment,
	ErrNameMustNotBeAHiddenDirectoryName,
	ErrNameMustNotContainConsecutiveHyphens,
	ErrNameMustNotContainPathSeparators,
	ErrNameMustNotHaveLeadingOrTrailingWhitespace,
	ErrNameMustNotStartOrEndWithAHyphen,
	ErrNoBackupPathSpecified,
	ErrNoExportPathSpecified,
	ErrNoLogFilesAvailableToExport,
	ErrNoLogFilesCouldBeExportedFoundAllReadsWritesFailedFirstError,
	ErrNoQueuedMessages,
	ErrNoUpdateSourceConfiguredSetOneInSettings,
	ErrNotADirectory,
	ErrNotAValidDesktopAgentBackupManifestJsonIsMissing,
	ErrOauthAndACustomAuthorizationHeaderCannotBothBeConfigured,
	ErrOauthAuthorizationFailed,
	ErrOauthAuthorizationFailed3,
	ErrOauthAuthorizationUrlIsEmpty,
	ErrOauthAuthorizationUrlIsMissingTheStateParameter,
	ErrOauthCallbackIsMissingTheAuthorizationCode,
	ErrOauthForMcpServerRequiresSecretStorageWhichIsUnavailable,
	ErrOauthIsOnlySupportedForRemoteMcpServersSseHttp,
	ErrOauthSessionIsEmpty,
	ErrOauthSessionIsMissingTheTokenEndpoint,
	ErrOneOffTaskIsMissingAnExecutionTime,
	ErrOneOffTasksMustSpecifyAnExecutionTime,
	ErrOnlyHttpHttpsIsSupportedGot,
	ErrOnlyImageAttachmentsAreSupported,
	ErrOriginalCommandDoesNotExist,
	ErrOriginalCommandNameIsInvalid,
	ErrOutsideWorkspaceApprovalModeIsRequired,
	ErrPersonaExceedsKbCurrentlyKbShortenItBeforeSaving,
	ErrPersonaFileIsNotARegularFile,
	ErrPersonaSettingsAreNotInitialized,
	ErrPluginComesFromMarketplaceNot,
	ErrPluginContainsALinkRejected,
	ErrPluginContainsANonRegularFileRejected,
	ErrPluginContainsNoValidSkillsInstallationRejected,
	ErrPluginDirectoryDoesNotExist,
	ErrPluginDirectoryExistsButIsNotRegistered,
	ErrPluginDoesNotExist,
	ErrPluginFileCountExceedsLimit,
	ErrPluginIsAlreadyInstalledUseUpdate,
	ErrPluginManagerIsNotInitialized,
	ErrPluginPathIsNotADirectory,
	ErrPluginSizeExceedsLimitMb,
	ErrPluginWasNotFoundInMarketplace,
	ErrPluginWasNotInstalledFromAMarketplaceAndCannotBeUpdatedFromOne,
	ErrPortIsNotAllowed,
	ErrProbeReadBackDoesNotMatchWhatWasWritten,
	ErrProbeReadFailed,
	ErrProbeWriteFailed,
	ErrRecipientIsEmpty,
	ErrRefusedToInstallAPluginIntoADirectoryThatContainsItsSource,
	ErrRefusedToUpdateAPluginInADirectoryThatContainsItsSource,
	ErrRelativePathSourceIsMissingPath,
	ErrResolvesToANonPublicAddressRejected,
	ErrRestoringPluginDirectoryFailedBackupKeptAt,
	ErrSenderIsEmpty,
	ErrServerNameIsRequired,
	ErrSessionDoesNotExist,
	ErrSessionIdIsRequired,
	ErrSessionIsCorruptedWritesAreBlockedToAvoidOverwritingTheFile,
	ErrSha256VerificationFailedExpectedGot,
	ErrShellArgumentsContainANewlineOrNulCannotRunSafelyUnderWindowsCmdExe,
	ErrShellArgumentsContainANulCharacterCannotExecute,
	ErrShellArgumentsContainWindowsCmdExeExpandsVarAndItCannotBeEscapedSafelyUseNonShellModeOrPutTheVariableInCommand,
	ErrShellCommandContainsANewlineOrNulCannotRunSafelyUnderWindowsCmdExe,
	ErrShellCommandContainsANulCharacterCannotExecute,
	ErrSkillMdMustNotBeALinkOrNonRegularFile,
	ErrSkillMdMustNotBeALinkOrNonRegularFile3,
	ErrSkillMdMustNotGoThroughALink,
	ErrSkillMdNameDoesNotMatchArchiveDirectoryName,
	ErrSkillMdNameDoesNotMatchDirectoryName,
	ErrSkillMdValidationFailed,
	ErrSkillPathMustNotBeALinkOrNonDirectory,
	ErrSkillToEditDoesNotExist,
	ErrSkillsDirectoryMustNotBeALinkOrANonDirectory,
	ErrSkillsDirectoryMustNotBeALinkOrNonDirectory,
	ErrSkillsDirectoryMustNotGoThroughALink,
	ErrSkillsProvidedByAPluginCannotBeDeleted,
	ErrSkillsProvidedByAPluginCannotBeEdited,
	ErrSmtpAuthenticationFailed,
	ErrSmtpIsIncompleteServerPortAccountAndPasswordAreRequired,
	ErrSourceIsMissingUrl,
	ErrStarttlsUpgradeFailed,
	ErrStdioModeRequiresACommand,
	ErrSubagentDescriptionExceedsTheCharacterLimit,
	ErrSubagentDoesNotExist,
	ErrSubagentHasAnInvalidSkillEntry,
	ErrSubagentHasAnInvalidToolEntry,
	ErrSubagentMaxTurnsIsInvalidMustBeBetween1And0UsesTheDefaultTurns,
	ErrSubagentMcpServersDoNotAcceptWildcardPickSpecificServers,
	ErrSubagentNameIsRequired,
	ErrSubagentNameIsReservedForTheBuiltInDefaultSubagentChooseAnotherName,
	ErrSubagentPromptExceedsThe64KbLimit,
	ErrSubdirectoryDoesNotExist,
	ErrSystemKeychainIsNotSupportedOnPlatform,
	ErrTaskFileIsInDegradedStateRepairItAndRestart,
	ErrTaskHasAnInvalidCronExpression,
	ErrTaskHasInvalidStatus,
	ErrTaskHasInvalidType,
	ErrTaskIdIsRequired,
	ErrTaskPromptCannotBeEmpty,
	ErrTheAppIsShuttingDownCannotInsertAMessage,
	ErrTheCurrentAgentDoesNotSupportSendingQueuedMessagesImmediately,
	ErrTheCurrentTurnIsStopping,
	ErrTheCurrentTurnIsWrappingUpPleaseSendAgainLater,
	ErrTheDefaultSubagentNameIsFixedToAndCannotBeChanged,
	ErrThePreviousTurnIsStillRunningOrTheAppIsShuttingDownPleaseTryAgainLater,
	ErrTheQueuedMessageHasAlreadyTakenEffectNoNeedToSendNow,
	ErrThereIsNoTurnInProgress,
	ErrThisSessionHasNoTurnsToExport,
	ErrTimeoutSecondsCannotBeNegative,
	ErrTooManyRedirectsMoreThan,
	ErrToolNameIsRequired,
	ErrTotalImageAttachmentSizeExceedsMb,
	ErrTurnRecordIsMissingData,
	ErrUnknownEventSupportedUserpromptsubmitPretoolusePosttooluseStopSessionstartSessionendPrecompactSubagentstop,
	ErrUnknownFailurePolicySupportedBlockAllow,
	ErrUnknownRecordType,
	ErrUnknownTaskType,
	ErrUnrecognizedUpdateInfoMissingTagNameOrVersion,
	ErrUnsupportedMcpAuthType,
	ErrUnsupportedMcpTransport,
	ErrUnsupportedPluginSourceType,
	ErrUpdateInfoExceedsBytes,
	ErrUpdateSourceMustBeAnHttpHttpsUrl,
	ErrUpdateSourceRequestFailed,
	ErrUpdateSourceReturnedStatus,
	ErrUpdateSourceUrlIsEmpty,
	ErrUrlIsEmpty,
	ErrUrlIsMissingAHost,
	ErrUrlMustNotContainAUsernamePassword,
	ErrUtilityModelDoesNotExistOrIsDisabled,
	ErrWebFetchCannotParseUrl,
	ErrWebFetchFailedToReadResponse,
	ErrWebFetchRequestFailed,
	ErrWebFetchUnsupportedContentType,
	ErrWebFetchUrlIsRequired,
	ErrWebSearchBraveApiKeyIsNotConfigured,
	ErrWebSearchFailedToParseBraveResponse,
	ErrWebSearchFailedToParseDuckduckgoPage,
	ErrWebSearchFailedToParseTavilyResponse,
	ErrWebSearchFailedToReadResponse,
	ErrWebSearchInvalidEndpointUrl,
	ErrWebSearchQueryIsRequired,
	ErrWebSearchRequestFailed,
	ErrWebSearchTavilyApiKeyIsNotConfigured,
	ErrWorkspaceDirectoryIsRequired,
	ErrWorkspaceIsNotInitialized,
	ErrWorkspaceMustNotBeInsideOrContainTheDataDirectory,
}
