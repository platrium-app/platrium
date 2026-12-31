/* eslint-disable */
import * as types from './graphql';
import type { TypedDocumentNode as DocumentNode } from '@graphql-typed-document-node/core';

/**
 * Map of all GraphQL operations in the project.
 *
 * This map has several performance disadvantages:
 * 1. It is not tree-shakeable, so it will include all operations in the project.
 * 2. It is not minifiable, so the string of a GraphQL query will be multiple times inside the bundle.
 * 3. It does not support dead code elimination, so it will add unused operations.
 *
 * Therefore it is highly recommended to use the babel or swc plugin for production.
 * Learn more about it here: https://the-guild.dev/graphql/codegen/plugins/presets/preset-client#reducing-bundle-size
 */
type Documents = {
    "\n  query GetAuthConfig {\n    tenantAuthConfig {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n": typeof types.GetAuthConfigDocument,
    "\n  query GetSubfolders($folderId: ID!, $after: String) {\n    folderContents(\n      folderId: $folderId\n      type: FOLDER\n      sort: { field: NAME }\n      first: 100\n      after: $after\n    ) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        node {\n          id\n          name\n        }\n      }\n    }\n  }\n": typeof types.GetSubfoldersDocument,
    "\n  mutation SetConfidentiality($itemId: ID!, $tagId: ID) {\n    setConfidentiality(itemId: $itemId, tagId: $tagId) {\n      id\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n    }\n  }\n": typeof types.SetConfidentialityDocument,
    "\n  mutation CreateFolder($parentId: ID!, $name: String!) {\n    createFolder(parentId: $parentId, name: $name) {\n      id\n      name\n    }\n  }\n": typeof types.CreateFolderDocument,
    "\n  mutation RenameItem($id: ID!, $newName: String!) {\n    renameItem(id: $id, newName: $newName) {\n      id\n      name\n    }\n  }\n": typeof types.RenameItemDocument,
    "\n  mutation MoveItem($id: ID!, $newParentId: ID!) {\n    moveItem(id: $id, newParentId: $newParentId) {\n      id\n      name\n      parentId\n    }\n  }\n": typeof types.MoveItemDocument,
    "\n  mutation CopyFile($fileId: ID!, $newParentId: ID!, $newName: String!) {\n    copyFile(fileId: $fileId, newParentId: $newParentId, newName: $newName) {\n      id\n      name\n      parentId\n    }\n  }\n": typeof types.CopyFileDocument,
    "\n  mutation TrashItems($ids: [ID!]!) {\n    deleteItems(ids: $ids) {\n      id\n      message\n    }\n  }\n": typeof types.TrashItemsDocument,
    "\n  query GetItemInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      createdAt\n      updatedAt\n      path {\n        id\n        name\n      }\n      ... on File {\n        size\n        mimeType\n        processing\n        versions {\n          id\n          name\n          isCurrent\n        }\n      }\n    }\n  }\n": typeof types.GetItemInfoDocument,
    "\n  query GetFileVersions($id: ID!) {\n    item(id: $id) {\n      id\n      name\n      myCapabilities\n      updatedAt\n      ... on File {\n        size\n        mimeType\n        versionId\n        versions {\n          id\n          name\n          size\n          createdAt\n          isCurrent\n          replacedUnseen\n        }\n      }\n    }\n  }\n": typeof types.GetFileVersionsDocument,
    "\n  mutation RestoreFileVersion($fileId: ID!, $versionId: ID!) {\n    restoreFileVersion(fileId: $fileId, versionId: $versionId) {\n      id\n    }\n  }\n": typeof types.RestoreFileVersionDocument,
    "\n  mutation RenameFileVersion($fileId: ID!, $versionId: ID!, $name: String) {\n    renameFileVersion(fileId: $fileId, versionId: $versionId, name: $name) {\n      id\n      name\n    }\n  }\n": typeof types.RenameFileVersionDocument,
    "\n  mutation DeleteFileVersion($fileId: ID!, $versionId: ID!) {\n    deleteFileVersion(fileId: $fileId, versionId: $versionId)\n  }\n": typeof types.DeleteFileVersionDocument,
    "\n  query ItemAccess($itemId: ID!) {\n    itemAccess(itemId: $itemId) {\n      itemId\n      inheritsPermissions\n      owner {\n        type\n        id\n        name\n        email\n        isYou\n      }\n      generalAccess {\n        level\n        role\n        noDownload\n        expiresAt\n      }\n      grants {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n      }\n      inherited {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n        inheritedFrom {\n          id\n          name\n        }\n      }\n    }\n  }\n": typeof types.ItemAccessDocument,
    "\n  query ShareRoles($itemId: ID!) {\n    shareRoles(itemId: $itemId) {\n      role\n      label\n      description\n      capabilities\n      downloadOptional\n    }\n  }\n": typeof types.ShareRolesDocument,
    "\n  query GeneralAccessOptions($itemId: ID!) {\n    generalAccessOptions(itemId: $itemId) {\n      level\n      label\n      blurb\n      roles\n      supportsExpiry\n    }\n  }\n": typeof types.GeneralAccessOptionsDocument,
    "\n  query SearchDirectory($query: String!, $first: Int, $exclude: ID) {\n    searchDirectory(\n      query: $query\n      first: $first\n      excludeAccessToItemId: $exclude\n    ) {\n      type\n      id\n      name\n      email\n    }\n  }\n": typeof types.SearchDirectoryDocument,
    "\n  mutation ShareItem($input: ShareInput!) {\n    shareItem(input: $input) {\n      id\n      subjectType\n      subjectId\n      subjectName\n      role\n      noDownload\n      capabilities\n      expiresAt\n    }\n  }\n": typeof types.ShareItemDocument,
    "\n  mutation RevokeAccess($grantId: ID!) {\n    revokeAccess(grantId: $grantId)\n  }\n": typeof types.RevokeAccessDocument,
    "\n  mutation SetGeneralAccess($input: GeneralAccessInput!) {\n    setGeneralAccess(input: $input) {\n      level\n      role\n      noDownload\n      expiresAt\n    }\n  }\n": typeof types.SetGeneralAccessDocument,
    "\n  mutation SetInheritance($itemId: ID!, $inherit: Boolean!) {\n    setInheritance(itemId: $itemId, inherit: $inherit)\n  }\n": typeof types.SetInheritanceDocument,
    "\n  query Search(\n    $text: String!\n    $filter: SearchFilter\n    $currentFolderId: ID\n    $typing: Boolean!\n    $first: Int\n    $after: String\n  ) {\n    search(\n      text: $text\n      filter: $filter\n      currentFolderId: $currentFolderId\n      typing: $typing\n      first: $first\n      after: $after\n    ) {\n      narrowed\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          location {\n            id\n            name\n          }\n          item {\n            id\n            name\n            type\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ... on File {\n              mimeType\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n": typeof types.SearchDocument,
    "\n  query AuditLog {\n    auditLog {\n      possible\n      types {\n        id\n        name\n        description\n        fields {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n      }\n      destination {\n        type\n        settings {\n          name\n          value\n        }\n        secretsSet\n        enabled\n        lastSuccessAt\n        failingSince\n        problem\n        dropped\n        droppedFrom\n        droppedTo\n      }\n    }\n  }\n": typeof types.AuditLogDocument,
    "\n  subscription AuditLogChanged {\n    auditLogChanged\n  }\n": typeof types.AuditLogChangedDocument,
    "\n  mutation SaveAuditDestination($type: String!, $settings: [FormValueInput!]!) {\n    saveAuditDestination(type: $type, settings: $settings) {\n      type\n    }\n  }\n": typeof types.SaveAuditDestinationDocument,
    "\n  mutation SetAuditLogEnabled($enabled: Boolean!) {\n    setAuditLogEnabled(enabled: $enabled) {\n      enabled\n    }\n  }\n": typeof types.SetAuditLogEnabledDocument,
    "\n  mutation TestAuditLog {\n    testAuditLog\n  }\n": typeof types.TestAuditLogDocument,
    "\n  mutation DeleteAuditDestination {\n    deleteAuditDestination\n  }\n": typeof types.DeleteAuditDestinationDocument,
    "\n  query License {\n    license {\n      state\n      users\n      overLimitSince\n      locksAt\n      problem\n      installationId\n      terms {\n        id\n        customer\n        plan\n        trial\n        billing\n        maxUsers\n        paidUntil\n        endsAt\n      }\n    }\n  }\n": typeof types.LicenseDocument,
    "\n  query EnterpriseAvailable {\n    enterpriseAvailable\n  }\n": typeof types.EnterpriseAvailableDocument,
    "\n  mutation CreateLicenseRequest {\n    createLicenseRequest\n  }\n": typeof types.CreateLicenseRequestDocument,
    "\n  mutation InstallLicense($text: String!) {\n    installLicense(text: $text) {\n      state\n    }\n  }\n": typeof types.InstallLicenseDocument,
    "\n  query GetIsMultiTenant {\n    serverInfo {\n      isMultiTenant\n    }\n  }\n": typeof types.GetIsMultiTenantDocument,
    "\n  query GetTenantAuthConfig($alias: String!) {\n    tenantAuthConfigByAlias(alias: $alias) {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n": typeof types.GetTenantAuthConfigDocument,
    "\n  query Provisioning {\n    provisioning {\n      url\n      providers {\n        id\n        name\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n        userCount\n        groupCount\n      }\n    }\n  }\n": typeof types.ProvisioningDocument,
    "\n  mutation CreateProvisioningToken($providerId: ID!) {\n    createProvisioningToken(providerId: $providerId) {\n      token\n      provider {\n        id\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n      }\n    }\n  }\n": typeof types.CreateProvisioningTokenDocument,
    "\n  mutation DisableProvisioning($providerId: ID!) {\n    disableProvisioning(providerId: $providerId) {\n      id\n      enabled\n      tokenPrefix\n      tokenCreatedAt\n      lastUsedAt\n    }\n  }\n": typeof types.DisableProvisioningDocument,
    "\n  query NewSamlProvider {\n    newSamlProvider {\n      id\n      entityId\n      acsUrl\n    }\n  }\n": typeof types.NewSamlProviderDocument,
    "\n  query SamlConnection($id: ID!) {\n    samlConnection(providerId: $id) {\n      serviceProvider {\n        id\n        entityId\n        acsUrl\n      }\n      metadataUrl\n      metadata {\n        entityId\n        signInUrl\n        expiresAt\n      }\n      attributes {\n        subject\n        email\n        name\n      }\n    }\n  }\n": typeof types.SamlConnectionDocument,
    "\n  mutation CheckSamlMetadata($metadata: SamlMetadataInput!) {\n    checkSamlMetadata(metadata: $metadata) {\n      entityId\n      signInUrl\n      expiresAt\n    }\n  }\n": typeof types.CheckSamlMetadataDocument,
    "\n  mutation CreateSamlProvider($input: CreateSamlProviderInput!) {\n    createSamlProvider(input: $input)\n  }\n": typeof types.CreateSamlProviderDocument,
    "\n  mutation UpdateSamlConnection(\n    $id: ID!\n    $metadata: SamlMetadataInput\n    $attributes: SamlAttributesInput!\n  ) {\n    updateSamlConnection(\n      providerId: $id\n      metadata: $metadata\n      attributes: $attributes\n    ) {\n      metadataUrl\n    }\n  }\n": typeof types.UpdateSamlConnectionDocument,
    "\n  query DeduplicationScope {\n    deduplicationScope\n  }\n": typeof types.DeduplicationScopeDocument,
    "\n  mutation SetDeduplicationScope($scope: DeduplicationScope!) {\n    setDeduplicationScope(scope: $scope)\n  }\n": typeof types.SetDeduplicationScopeDocument,
    "\n  query TenantStorage {\n    storagePools {\n      id\n      name\n    }\n    tenantStorage {\n      tenantId\n      tenantName\n      pool\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n    }\n  }\n": typeof types.TenantStorageDocument,
    "\n  query TenantNames {\n    tenants {\n      id\n      name\n    }\n  }\n": typeof types.TenantNamesDocument,
    "\n  subscription TenantStorageChanged {\n    storageBackendsChanged\n  }\n": typeof types.TenantStorageChangedDocument,
    "\n  mutation AddStoragePool($name: String!) {\n    addStoragePool(name: $name) {\n      id\n    }\n  }\n": typeof types.AddStoragePoolDocument,
    "\n  mutation RenameStoragePool($id: ID!, $name: String!) {\n    renameStoragePool(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n": typeof types.RenameStoragePoolDocument,
    "\n  mutation RemoveStoragePool($id: ID!) {\n    removeStoragePool(id: $id)\n  }\n": typeof types.RemoveStoragePoolDocument,
    "\n  mutation SetStorageBackendPool($id: ID!, $pool: ID!) {\n    setStorageBackendPool(id: $id, pool: $pool) {\n      id\n    }\n  }\n": typeof types.SetStorageBackendPoolDocument,
    "\n  mutation SetTenantStoragePool($tenantId: ID!, $pool: ID!) {\n    setTenantStoragePool(tenantId: $tenantId, pool: $pool) {\n      tenantId\n    }\n  }\n": typeof types.SetTenantStoragePoolDocument,
    "\n  mutation PauseTenantStorageMove($tenantId: ID!) {\n    pauseTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n": typeof types.PauseTenantStorageMoveDocument,
    "\n  mutation ResumeTenantStorageMove($tenantId: ID!) {\n    resumeTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n": typeof types.ResumeTenantStorageMoveDocument,
    "\n  query Tenants {\n    tenants {\n      id\n      alias\n      name\n      isNative\n      createdAt\n      userCount\n      storageUsed\n      storageLimit\n    }\n  }\n": typeof types.TenantsDocument,
    "\n  mutation CreateTenant($input: CreateTenantInput!) {\n    createTenant(input: $input) {\n      id\n    }\n  }\n": typeof types.CreateTenantDocument,
    "\n  mutation UpdateTenant($id: ID!, $name: String!, $storageLimit: Int64) {\n    updateTenant(id: $id, name: $name, storageLimit: $storageLimit) {\n      id\n      name\n      storageLimit\n    }\n  }\n": typeof types.UpdateTenantDocument,
    "\n  query GetMe {\n    me {\n      userId\n      tenantId\n      tenantName\n      email\n      displayName\n      role\n      permissions\n      assignableRoles\n    }\n  }\n": typeof types.GetMeDocument,
    "\n  query ConfidentialityTags {\n    confidentialityTags {\n      id\n      name\n      description\n      color\n    }\n  }\n": typeof types.ConfidentialityTagsDocument,
    "\n  subscription RootsChanged($rootIds: [ID!]!) {\n    rootsChanged(rootIds: $rootIds)\n  }\n": typeof types.RootsChangedDocument,
    "\n  mutation CreateConfidentialityTag($input: ConfidentialityTagInput!) {\n    createConfidentialityTag(input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n": typeof types.CreateConfidentialityTagDocument,
    "\n  mutation UpdateConfidentialityTag($id: ID!, $input: ConfidentialityTagInput!) {\n    updateConfidentialityTag(id: $id, input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n": typeof types.UpdateConfidentialityTagDocument,
    "\n  mutation OrderConfidentialityTags($ids: [ID!]!) {\n    orderConfidentialityTags(ids: $ids) {\n      id\n    }\n  }\n": typeof types.OrderConfidentialityTagsDocument,
    "\n  mutation DeleteConfidentialityTag($id: ID!) {\n    deleteConfidentialityTag(id: $id)\n  }\n": typeof types.DeleteConfidentialityTagDocument,
    "\n  query AdminGroups($first: Int, $after: String, $search: String) {\n    adminGroups(first: $first, after: $after, search: $search) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          createdAt\n          userCount\n          editable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n": typeof types.AdminGroupsDocument,
    "\n  query GroupMembers($groupId: ID!, $first: Int, $after: String) {\n    adminGroups(groupId: $groupId, first: 200) {\n      edges {\n        cursor\n        node {\n          id\n          name\n          userCount\n        }\n      }\n    }\n    adminUsers(groupId: $groupId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          disabled\n        }\n      }\n    }\n  }\n": typeof types.GroupMembersDocument,
    "\n  mutation CreateGroup($name: String!) {\n    createGroup(name: $name) {\n      id\n      name\n      createdAt\n      userCount\n      editable\n      source {\n        id\n        name\n        type\n        isLocal\n      }\n    }\n  }\n": typeof types.CreateGroupDocument,
    "\n  mutation RenameGroup($id: ID!, $name: String!) {\n    renameGroup(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n": typeof types.RenameGroupDocument,
    "\n  mutation DeleteGroup($id: ID!) {\n    deleteGroup(id: $id)\n  }\n": typeof types.DeleteGroupDocument,
    "\n  mutation AddGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    addGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n": typeof types.AddGroupMembersDocument,
    "\n  mutation RemoveGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    removeGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n": typeof types.RemoveGroupMembersDocument,
    "\n  query IdentityProviders {\n    identityProviders {\n      id\n      name\n      type\n      isLocal\n      enabled\n      jitUsers\n      defaultRole\n      allowedEmailDomains\n      userCount\n      config {\n        __typename\n        ... on OidcConfig {\n          issuer\n          clientId\n          scopes\n          subjectClaim\n          emailClaim\n          nameClaim\n          pictureClaim\n          requireEmailVerified\n          extraAuthParams {\n            name\n            value\n          }\n          redirectUri\n        }\n      }\n    }\n  }\n": typeof types.IdentityProvidersDocument,
    "\n  mutation CreateIdentityProvider($input: CreateIdentityProviderInput!) {\n    createIdentityProvider(input: $input) {\n      id\n      config {\n        __typename\n        ... on OidcConfig {\n          redirectUri\n        }\n      }\n    }\n  }\n": typeof types.CreateIdentityProviderDocument,
    "\n  mutation UpdateIdentityProvider(\n    $id: ID!\n    $input: UpdateIdentityProviderInput!\n  ) {\n    updateIdentityProvider(id: $id, input: $input) {\n      id\n    }\n  }\n": typeof types.UpdateIdentityProviderDocument,
    "\n  mutation UpdateOidcConfig($id: ID!, $input: UpdateOidcConfigInput!) {\n    updateOidcConfig(id: $id, input: $input) {\n      id\n    }\n  }\n": typeof types.UpdateOidcConfigDocument,
    "\n  mutation SetIdentityProviderEnabled($id: ID!, $enabled: Boolean!) {\n    setIdentityProviderEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n": typeof types.SetIdentityProviderEnabledDocument,
    "\n  mutation DeleteIdentityProvider($id: ID!) {\n    deleteIdentityProvider(id: $id)\n  }\n": typeof types.DeleteIdentityProviderDocument,
    "\n  mutation TestOidcDiscovery($issuer: String!) {\n    testOidcDiscovery(issuer: $issuer) {\n      ok\n      message\n      authorizationEndpoint\n      tokenEndpoint\n      scopesSupported\n      supportsPkce\n    }\n  }\n": typeof types.TestOidcDiscoveryDocument,
    "\n  query BackgroundJobs {\n    backgroundJobs {\n      id\n      group\n      description\n      args {\n        name\n        type\n        required\n        help\n      }\n      intervalSeconds\n      nextRunAt\n      state\n      waiting\n      startedAt\n      finishedAt\n      error\n      result\n    }\n  }\n": typeof types.BackgroundJobsDocument,
    "\n  mutation RequestJob($id: ID!, $args: Map) {\n    requestJob(id: $id, args: $args) {\n      id\n      state\n      waiting\n    }\n  }\n": typeof types.RequestJobDocument,
    "\n  query WorkerQueues {\n    workerQueues {\n      id\n      name\n      ownerKind\n      ownerId\n      backend\n      attributes {\n        name\n        value\n      }\n      jobGroup\n      replaced\n      createdAt\n      keyFields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n    }\n  }\n": typeof types.WorkerQueuesDocument,
    "\n  query WorkerQueueProblems {\n    workerQueues {\n      id\n      problem\n      warning\n    }\n  }\n": typeof types.WorkerQueueProblemsDocument,
    "\n  mutation ChangeWorkerQueueKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeWorkerQueueKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n": typeof types.ChangeWorkerQueueKeysDocument,
    "\n  mutation RemoveWorkerQueue($id: ID!, $force: Boolean!) {\n    removeWorkerQueue(id: $id, force: $force)\n  }\n": typeof types.RemoveWorkerQueueDocument,
    "\n  query StorageBackendTypes {\n    storageBackendTypes {\n      id\n      title\n      description\n      canSetUpByHand\n      fields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n      before {\n        text\n        code\n        for\n      }\n      beforeByHand {\n        text\n        code\n        for\n      }\n      steps {\n        key\n        title\n        byHand\n      }\n    }\n  }\n": typeof types.StorageBackendTypesDocument,
    "\n  query StorageBackends {\n    storagePools {\n      id\n      name\n      strategy\n    }\n    storageBackends {\n      id\n      pool\n      name\n      type\n      typeTitle\n      state\n      problem\n      settings {\n        name\n        value\n      }\n      secretsSet\n      byHand\n      webhook {\n        url\n        tokenCreatedAt\n        replacing\n      }\n      steps {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      teardown {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      leaves\n      stays\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n      createdAt\n    }\n  }\n": typeof types.StorageBackendsDocument,
    "\n  subscription StorageBackendsChanged {\n    storageBackendsChanged\n  }\n": typeof types.StorageBackendsChangedDocument,
    "\n  mutation AddStorageBackend($input: AddStorageBackendInput!) {\n    addStorageBackend(input: $input) {\n      id\n    }\n  }\n": typeof types.AddStorageBackendDocument,
    "\n  mutation RenameStorageBackend($id: ID!, $name: String!) {\n    renameStorageBackend(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n": typeof types.RenameStorageBackendDocument,
    "\n  mutation ReconfigureStorageBackend(\n    $id: ID!\n    $settings: [FormValueInput!]!\n    $byHand: Boolean!\n  ) {\n    reconfigureStorageBackend(id: $id, settings: $settings, byHand: $byHand) {\n      id\n    }\n  }\n": typeof types.ReconfigureStorageBackendDocument,
    "\n  mutation CompleteStorageStep(\n    $id: ID!\n    $step: String!\n    $values: [FormValueInput!]!\n  ) {\n    completeStorageStep(id: $id, step: $step, values: $values) {\n      id\n    }\n  }\n": typeof types.CompleteStorageStepDocument,
    "\n  mutation ChangeStorageBackendKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeStorageBackendKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n": typeof types.ChangeStorageBackendKeysDocument,
    "\n  mutation CreateStorageWebhookToken($id: ID!) {\n    createStorageWebhookToken(id: $id)\n  }\n": typeof types.CreateStorageWebhookTokenDocument,
    "\n  mutation RetryStorageBackend($id: ID!, $fromStep: String) {\n    retryStorageBackend(id: $id, fromStep: $fromStep) {\n      id\n    }\n  }\n": typeof types.RetryStorageBackendDocument,
    "\n  mutation SetStorageBackendEnabled($id: ID!, $enabled: Boolean!) {\n    setStorageBackendEnabled(id: $id, enabled: $enabled) {\n      id\n      state\n    }\n  }\n": typeof types.SetStorageBackendEnabledDocument,
    "\n  mutation MoveStorageBackendFiles($id: ID!, $to: ID!) {\n    moveStorageBackendFiles(id: $id, to: $to) {\n      id\n    }\n  }\n": typeof types.MoveStorageBackendFilesDocument,
    "\n  mutation PauseStorageMove($id: ID!) {\n    pauseStorageMove(id: $id) {\n      id\n    }\n  }\n": typeof types.PauseStorageMoveDocument,
    "\n  mutation ResumeStorageMove($id: ID!) {\n    resumeStorageMove(id: $id) {\n      id\n    }\n  }\n": typeof types.ResumeStorageMoveDocument,
    "\n  mutation StopStorageMove($id: ID!) {\n    stopStorageMove(id: $id) {\n      id\n    }\n  }\n": typeof types.StopStorageMoveDocument,
    "\n  mutation SetStoragePoolStrategy($id: ID!, $strategy: StorageStrategy!) {\n    setStoragePoolStrategy(id: $id, strategy: $strategy) {\n      id\n      strategy\n    }\n  }\n": typeof types.SetStoragePoolStrategyDocument,
    "\n  mutation RemoveStorageBackend($id: ID!) {\n    removeStorageBackend(id: $id)\n  }\n": typeof types.RemoveStorageBackendDocument,
    "\n  mutation RemoveStorageBackendAnyway($id: ID!) {\n    removeStorageBackendAnyway(id: $id)\n  }\n": typeof types.RemoveStorageBackendAnywayDocument,
    "\n  query StorageSettings {\n    storageSettings {\n      privateDriveQuota\n      sharedDriveQuota\n      countVersions\n      totalUsed\n      totalQuota\n    }\n  }\n": typeof types.StorageSettingsDocument,
    "\n  query AdminDrives($first: Int, $after: String, $search: String, $driveType: DriveType) {\n    adminDrives(first: $first, after: $after, search: $search, driveType: $driveType) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          owner {\n            id\n            name\n            email\n          }\n          limitKind\n          metadata {\n            driveType\n            storageUsed\n            versionsUsed\n            storageQuota\n            countsVersions\n          }\n        }\n      }\n    }\n  }\n": typeof types.AdminDrivesDocument,
    "\n  mutation UpdateStorageSettings($input: StorageSettingsInput!) {\n    updateStorageSettings(input: $input) {\n      totalUsed\n    }\n  }\n": typeof types.UpdateStorageSettingsDocument,
    "\n  mutation SetDriveLimit($driveId: ID!, $kind: DriveLimitKind!, $bytes: Int64) {\n    setDriveLimit(driveId: $driveId, kind: $kind, bytes: $bytes) {\n      id\n      limitKind\n      metadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n": typeof types.SetDriveLimitDocument,
    "\n  query AdminUsers(\n    $first: Int\n    $after: String\n    $search: String\n    $sourceId: ID\n    $status: UserStatus\n  ) {\n    adminUsers(\n      first: $first\n      after: $after\n      search: $search\n      sourceId: $sourceId\n      status: $status\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          role\n          disabled\n          disabledAt\n          createdAt\n          editableFields\n          manageable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n": typeof types.AdminUsersDocument,
    "\n  query AdminIdentitySources {\n    adminIdentitySources {\n      id\n      name\n      type\n      isLocal\n    }\n  }\n": typeof types.AdminIdentitySourcesDocument,
    "\n  mutation CreateLocalUser($input: CreateLocalUserInput!) {\n    createLocalUser(input: $input) {\n      id\n    }\n  }\n": typeof types.CreateLocalUserDocument,
    "\n  mutation UpdateUser($id: ID!, $input: UpdateUserInput!) {\n    updateUser(id: $id, input: $input) {\n      id\n      displayName\n      role\n      manageable\n      editableFields\n    }\n  }\n": typeof types.UpdateUserDocument,
    "\n  mutation ResetLocalUserPassword($id: ID!, $password: String!) {\n    resetLocalUserPassword(id: $id, password: $password)\n  }\n": typeof types.ResetLocalUserPasswordDocument,
    "\n  mutation SetUserDisabled($id: ID!, $disabled: Boolean!) {\n    setUserDisabled(id: $id, disabled: $disabled) {\n      id\n      disabled\n      disabledAt\n    }\n  }\n": typeof types.SetUserDisabledDocument,
    "\n  query WorkspaceApps {\n    workspaceReady\n    workspaceApps {\n      id\n      name\n      protocol\n      url\n      enabled\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n": typeof types.WorkspaceAppsDocument,
    "\n  mutation CreateWorkspaceApp($input: WorkspaceAppInput!) {\n    createWorkspaceApp(input: $input) {\n      id\n    }\n  }\n": typeof types.CreateWorkspaceAppDocument,
    "\n  mutation UpdateWorkspaceApp($id: ID!, $input: WorkspaceAppInput!) {\n    updateWorkspaceApp(id: $id, input: $input) {\n      id\n      name\n      protocol\n      url\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n": typeof types.UpdateWorkspaceAppDocument,
    "\n  mutation SetWorkspaceAppEnabled($id: ID!, $enabled: Boolean!) {\n    setWorkspaceAppEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n": typeof types.SetWorkspaceAppEnabledDocument,
    "\n  mutation CheckWorkspaceApp($id: ID!) {\n    checkWorkspaceApp(id: $id) {\n      id\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n": typeof types.CheckWorkspaceAppDocument,
    "\n  mutation DeleteWorkspaceApp($id: ID!) {\n    deleteWorkspaceApp(id: $id)\n  }\n": typeof types.DeleteWorkspaceAppDocument,
    "\n  query GetDrives {\n    drives {\n      id\n      name\n      driveMetadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n": typeof types.GetDrivesDocument,
    "\n  query CanCreateSharedDrive {\n    canCreateSharedDrive\n  }\n": typeof types.CanCreateSharedDriveDocument,
    "\n  mutation CreateSharedDrive($name: String!) {\n    createSharedDrive(name: $name) {\n      id\n      name\n    }\n  }\n": typeof types.CreateSharedDriveDocument,
    "\n  query PreviewItem($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ... on File {\n        workspaceApp {\n          id\n          name\n          canEdit\n        }\n      }\n    }\n  }\n": typeof types.PreviewItemDocument,
    "\n  mutation OpenInWorkspaceApp($fileId: ID!) {\n    openInWorkspaceApp(fileId: $fileId) {\n      link\n      token\n      endsAt\n    }\n  }\n": typeof types.OpenInWorkspaceAppDocument,
    "\n  mutation SetFolderColor($id: ID!, $color: ItemColor) {\n    setFolderColor(id: $id, color: $color) {\n      id\n      color\n    }\n  }\n": typeof types.SetFolderColorDocument,
    "\n  query GetFolderInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n      path {\n        id\n        name\n      }\n    }\n  }\n": typeof types.GetFolderInfoDocument,
    "\n  query GetFolderContents(\n    $folderId: ID!\n    $sort: ItemSort\n    $first: Int\n    $after: String\n  ) {\n    folderContents(\n      folderId: $folderId\n      sort: $sort\n      first: $first\n      after: $after\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          parentId\n          name\n          type\n          myCapabilities\n          createdAt\n          updatedAt\n          confidentiality {\n            id\n            name\n            description\n            color\n          }\n          ownConfidentiality {\n            id\n          }\n          ... on File {\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n          }\n          ... on Folder {\n            color\n          }\n        }\n      }\n    }\n  }\n": typeof types.GetFolderContentsDocument,
    "\n  query RecentFiles($first: Int, $after: String) {\n    recentFiles(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          at\n          edited\n          file {\n            id\n            parentId\n            name\n            type\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n          }\n        }\n      }\n    }\n  }\n": typeof types.RecentFilesDocument,
    "\n  query RecentlyShared($first: Int) {\n    recentlyShared(first: $first) {\n      role\n      sharedAt\n      item {\n        id\n        parentId\n        name\n        type\n        myCapabilities\n        createdAt\n        updatedAt\n        confidentiality {\n          id\n          name\n          description\n          color\n        }\n        ownConfidentiality {\n          id\n        }\n        ... on File {\n          size\n          mimeType\n          processing\n          versionId\n          hasThumbnail\n        }\n        ... on Folder {\n          color\n        }\n      }\n    }\n  }\n": typeof types.RecentlySharedDocument,
    "\n  mutation NoteOpened($fileId: ID!) {\n    noteOpened(fileId: $fileId)\n  }\n": typeof types.NoteOpenedDocument,
    "\n  query GetSharedWithMe($first: Int, $after: String) {\n    sharedWithMe(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          role\n          item {\n            id\n            parentId\n            name\n            type\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n            ... on File {\n              size\n              mimeType\n              processing\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n": typeof types.GetSharedWithMeDocument,
    "\n  query GetTrash($driveId: ID!, $first: Int, $after: String) {\n    trash(driveId: $driveId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          trashedAt\n          purgeAfter\n          item {\n            id\n            name\n            type\n            myCapabilities\n            ... on File {\n              size\n              mimeType\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n": typeof types.GetTrashDocument,
    "\n  mutation RestoreItems($ids: [ID!]!) {\n    restoreItems(ids: $ids) {\n      id\n      message\n    }\n  }\n": typeof types.RestoreItemsDocument,
    "\n  mutation DeleteForever($ids: [ID!]!) {\n    deleteForever(ids: $ids) {\n      id\n      message\n    }\n  }\n": typeof types.DeleteForeverDocument,
};
const documents: Documents = {
    "\n  query GetAuthConfig {\n    tenantAuthConfig {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n": types.GetAuthConfigDocument,
    "\n  query GetSubfolders($folderId: ID!, $after: String) {\n    folderContents(\n      folderId: $folderId\n      type: FOLDER\n      sort: { field: NAME }\n      first: 100\n      after: $after\n    ) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        node {\n          id\n          name\n        }\n      }\n    }\n  }\n": types.GetSubfoldersDocument,
    "\n  mutation SetConfidentiality($itemId: ID!, $tagId: ID) {\n    setConfidentiality(itemId: $itemId, tagId: $tagId) {\n      id\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n    }\n  }\n": types.SetConfidentialityDocument,
    "\n  mutation CreateFolder($parentId: ID!, $name: String!) {\n    createFolder(parentId: $parentId, name: $name) {\n      id\n      name\n    }\n  }\n": types.CreateFolderDocument,
    "\n  mutation RenameItem($id: ID!, $newName: String!) {\n    renameItem(id: $id, newName: $newName) {\n      id\n      name\n    }\n  }\n": types.RenameItemDocument,
    "\n  mutation MoveItem($id: ID!, $newParentId: ID!) {\n    moveItem(id: $id, newParentId: $newParentId) {\n      id\n      name\n      parentId\n    }\n  }\n": types.MoveItemDocument,
    "\n  mutation CopyFile($fileId: ID!, $newParentId: ID!, $newName: String!) {\n    copyFile(fileId: $fileId, newParentId: $newParentId, newName: $newName) {\n      id\n      name\n      parentId\n    }\n  }\n": types.CopyFileDocument,
    "\n  mutation TrashItems($ids: [ID!]!) {\n    deleteItems(ids: $ids) {\n      id\n      message\n    }\n  }\n": types.TrashItemsDocument,
    "\n  query GetItemInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      createdAt\n      updatedAt\n      path {\n        id\n        name\n      }\n      ... on File {\n        size\n        mimeType\n        processing\n        versions {\n          id\n          name\n          isCurrent\n        }\n      }\n    }\n  }\n": types.GetItemInfoDocument,
    "\n  query GetFileVersions($id: ID!) {\n    item(id: $id) {\n      id\n      name\n      myCapabilities\n      updatedAt\n      ... on File {\n        size\n        mimeType\n        versionId\n        versions {\n          id\n          name\n          size\n          createdAt\n          isCurrent\n          replacedUnseen\n        }\n      }\n    }\n  }\n": types.GetFileVersionsDocument,
    "\n  mutation RestoreFileVersion($fileId: ID!, $versionId: ID!) {\n    restoreFileVersion(fileId: $fileId, versionId: $versionId) {\n      id\n    }\n  }\n": types.RestoreFileVersionDocument,
    "\n  mutation RenameFileVersion($fileId: ID!, $versionId: ID!, $name: String) {\n    renameFileVersion(fileId: $fileId, versionId: $versionId, name: $name) {\n      id\n      name\n    }\n  }\n": types.RenameFileVersionDocument,
    "\n  mutation DeleteFileVersion($fileId: ID!, $versionId: ID!) {\n    deleteFileVersion(fileId: $fileId, versionId: $versionId)\n  }\n": types.DeleteFileVersionDocument,
    "\n  query ItemAccess($itemId: ID!) {\n    itemAccess(itemId: $itemId) {\n      itemId\n      inheritsPermissions\n      owner {\n        type\n        id\n        name\n        email\n        isYou\n      }\n      generalAccess {\n        level\n        role\n        noDownload\n        expiresAt\n      }\n      grants {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n      }\n      inherited {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n        inheritedFrom {\n          id\n          name\n        }\n      }\n    }\n  }\n": types.ItemAccessDocument,
    "\n  query ShareRoles($itemId: ID!) {\n    shareRoles(itemId: $itemId) {\n      role\n      label\n      description\n      capabilities\n      downloadOptional\n    }\n  }\n": types.ShareRolesDocument,
    "\n  query GeneralAccessOptions($itemId: ID!) {\n    generalAccessOptions(itemId: $itemId) {\n      level\n      label\n      blurb\n      roles\n      supportsExpiry\n    }\n  }\n": types.GeneralAccessOptionsDocument,
    "\n  query SearchDirectory($query: String!, $first: Int, $exclude: ID) {\n    searchDirectory(\n      query: $query\n      first: $first\n      excludeAccessToItemId: $exclude\n    ) {\n      type\n      id\n      name\n      email\n    }\n  }\n": types.SearchDirectoryDocument,
    "\n  mutation ShareItem($input: ShareInput!) {\n    shareItem(input: $input) {\n      id\n      subjectType\n      subjectId\n      subjectName\n      role\n      noDownload\n      capabilities\n      expiresAt\n    }\n  }\n": types.ShareItemDocument,
    "\n  mutation RevokeAccess($grantId: ID!) {\n    revokeAccess(grantId: $grantId)\n  }\n": types.RevokeAccessDocument,
    "\n  mutation SetGeneralAccess($input: GeneralAccessInput!) {\n    setGeneralAccess(input: $input) {\n      level\n      role\n      noDownload\n      expiresAt\n    }\n  }\n": types.SetGeneralAccessDocument,
    "\n  mutation SetInheritance($itemId: ID!, $inherit: Boolean!) {\n    setInheritance(itemId: $itemId, inherit: $inherit)\n  }\n": types.SetInheritanceDocument,
    "\n  query Search(\n    $text: String!\n    $filter: SearchFilter\n    $currentFolderId: ID\n    $typing: Boolean!\n    $first: Int\n    $after: String\n  ) {\n    search(\n      text: $text\n      filter: $filter\n      currentFolderId: $currentFolderId\n      typing: $typing\n      first: $first\n      after: $after\n    ) {\n      narrowed\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          location {\n            id\n            name\n          }\n          item {\n            id\n            name\n            type\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ... on File {\n              mimeType\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n": types.SearchDocument,
    "\n  query AuditLog {\n    auditLog {\n      possible\n      types {\n        id\n        name\n        description\n        fields {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n      }\n      destination {\n        type\n        settings {\n          name\n          value\n        }\n        secretsSet\n        enabled\n        lastSuccessAt\n        failingSince\n        problem\n        dropped\n        droppedFrom\n        droppedTo\n      }\n    }\n  }\n": types.AuditLogDocument,
    "\n  subscription AuditLogChanged {\n    auditLogChanged\n  }\n": types.AuditLogChangedDocument,
    "\n  mutation SaveAuditDestination($type: String!, $settings: [FormValueInput!]!) {\n    saveAuditDestination(type: $type, settings: $settings) {\n      type\n    }\n  }\n": types.SaveAuditDestinationDocument,
    "\n  mutation SetAuditLogEnabled($enabled: Boolean!) {\n    setAuditLogEnabled(enabled: $enabled) {\n      enabled\n    }\n  }\n": types.SetAuditLogEnabledDocument,
    "\n  mutation TestAuditLog {\n    testAuditLog\n  }\n": types.TestAuditLogDocument,
    "\n  mutation DeleteAuditDestination {\n    deleteAuditDestination\n  }\n": types.DeleteAuditDestinationDocument,
    "\n  query License {\n    license {\n      state\n      users\n      overLimitSince\n      locksAt\n      problem\n      installationId\n      terms {\n        id\n        customer\n        plan\n        trial\n        billing\n        maxUsers\n        paidUntil\n        endsAt\n      }\n    }\n  }\n": types.LicenseDocument,
    "\n  query EnterpriseAvailable {\n    enterpriseAvailable\n  }\n": types.EnterpriseAvailableDocument,
    "\n  mutation CreateLicenseRequest {\n    createLicenseRequest\n  }\n": types.CreateLicenseRequestDocument,
    "\n  mutation InstallLicense($text: String!) {\n    installLicense(text: $text) {\n      state\n    }\n  }\n": types.InstallLicenseDocument,
    "\n  query GetIsMultiTenant {\n    serverInfo {\n      isMultiTenant\n    }\n  }\n": types.GetIsMultiTenantDocument,
    "\n  query GetTenantAuthConfig($alias: String!) {\n    tenantAuthConfigByAlias(alias: $alias) {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n": types.GetTenantAuthConfigDocument,
    "\n  query Provisioning {\n    provisioning {\n      url\n      providers {\n        id\n        name\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n        userCount\n        groupCount\n      }\n    }\n  }\n": types.ProvisioningDocument,
    "\n  mutation CreateProvisioningToken($providerId: ID!) {\n    createProvisioningToken(providerId: $providerId) {\n      token\n      provider {\n        id\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n      }\n    }\n  }\n": types.CreateProvisioningTokenDocument,
    "\n  mutation DisableProvisioning($providerId: ID!) {\n    disableProvisioning(providerId: $providerId) {\n      id\n      enabled\n      tokenPrefix\n      tokenCreatedAt\n      lastUsedAt\n    }\n  }\n": types.DisableProvisioningDocument,
    "\n  query NewSamlProvider {\n    newSamlProvider {\n      id\n      entityId\n      acsUrl\n    }\n  }\n": types.NewSamlProviderDocument,
    "\n  query SamlConnection($id: ID!) {\n    samlConnection(providerId: $id) {\n      serviceProvider {\n        id\n        entityId\n        acsUrl\n      }\n      metadataUrl\n      metadata {\n        entityId\n        signInUrl\n        expiresAt\n      }\n      attributes {\n        subject\n        email\n        name\n      }\n    }\n  }\n": types.SamlConnectionDocument,
    "\n  mutation CheckSamlMetadata($metadata: SamlMetadataInput!) {\n    checkSamlMetadata(metadata: $metadata) {\n      entityId\n      signInUrl\n      expiresAt\n    }\n  }\n": types.CheckSamlMetadataDocument,
    "\n  mutation CreateSamlProvider($input: CreateSamlProviderInput!) {\n    createSamlProvider(input: $input)\n  }\n": types.CreateSamlProviderDocument,
    "\n  mutation UpdateSamlConnection(\n    $id: ID!\n    $metadata: SamlMetadataInput\n    $attributes: SamlAttributesInput!\n  ) {\n    updateSamlConnection(\n      providerId: $id\n      metadata: $metadata\n      attributes: $attributes\n    ) {\n      metadataUrl\n    }\n  }\n": types.UpdateSamlConnectionDocument,
    "\n  query DeduplicationScope {\n    deduplicationScope\n  }\n": types.DeduplicationScopeDocument,
    "\n  mutation SetDeduplicationScope($scope: DeduplicationScope!) {\n    setDeduplicationScope(scope: $scope)\n  }\n": types.SetDeduplicationScopeDocument,
    "\n  query TenantStorage {\n    storagePools {\n      id\n      name\n    }\n    tenantStorage {\n      tenantId\n      tenantName\n      pool\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n    }\n  }\n": types.TenantStorageDocument,
    "\n  query TenantNames {\n    tenants {\n      id\n      name\n    }\n  }\n": types.TenantNamesDocument,
    "\n  subscription TenantStorageChanged {\n    storageBackendsChanged\n  }\n": types.TenantStorageChangedDocument,
    "\n  mutation AddStoragePool($name: String!) {\n    addStoragePool(name: $name) {\n      id\n    }\n  }\n": types.AddStoragePoolDocument,
    "\n  mutation RenameStoragePool($id: ID!, $name: String!) {\n    renameStoragePool(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n": types.RenameStoragePoolDocument,
    "\n  mutation RemoveStoragePool($id: ID!) {\n    removeStoragePool(id: $id)\n  }\n": types.RemoveStoragePoolDocument,
    "\n  mutation SetStorageBackendPool($id: ID!, $pool: ID!) {\n    setStorageBackendPool(id: $id, pool: $pool) {\n      id\n    }\n  }\n": types.SetStorageBackendPoolDocument,
    "\n  mutation SetTenantStoragePool($tenantId: ID!, $pool: ID!) {\n    setTenantStoragePool(tenantId: $tenantId, pool: $pool) {\n      tenantId\n    }\n  }\n": types.SetTenantStoragePoolDocument,
    "\n  mutation PauseTenantStorageMove($tenantId: ID!) {\n    pauseTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n": types.PauseTenantStorageMoveDocument,
    "\n  mutation ResumeTenantStorageMove($tenantId: ID!) {\n    resumeTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n": types.ResumeTenantStorageMoveDocument,
    "\n  query Tenants {\n    tenants {\n      id\n      alias\n      name\n      isNative\n      createdAt\n      userCount\n      storageUsed\n      storageLimit\n    }\n  }\n": types.TenantsDocument,
    "\n  mutation CreateTenant($input: CreateTenantInput!) {\n    createTenant(input: $input) {\n      id\n    }\n  }\n": types.CreateTenantDocument,
    "\n  mutation UpdateTenant($id: ID!, $name: String!, $storageLimit: Int64) {\n    updateTenant(id: $id, name: $name, storageLimit: $storageLimit) {\n      id\n      name\n      storageLimit\n    }\n  }\n": types.UpdateTenantDocument,
    "\n  query GetMe {\n    me {\n      userId\n      tenantId\n      tenantName\n      email\n      displayName\n      role\n      permissions\n      assignableRoles\n    }\n  }\n": types.GetMeDocument,
    "\n  query ConfidentialityTags {\n    confidentialityTags {\n      id\n      name\n      description\n      color\n    }\n  }\n": types.ConfidentialityTagsDocument,
    "\n  subscription RootsChanged($rootIds: [ID!]!) {\n    rootsChanged(rootIds: $rootIds)\n  }\n": types.RootsChangedDocument,
    "\n  mutation CreateConfidentialityTag($input: ConfidentialityTagInput!) {\n    createConfidentialityTag(input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n": types.CreateConfidentialityTagDocument,
    "\n  mutation UpdateConfidentialityTag($id: ID!, $input: ConfidentialityTagInput!) {\n    updateConfidentialityTag(id: $id, input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n": types.UpdateConfidentialityTagDocument,
    "\n  mutation OrderConfidentialityTags($ids: [ID!]!) {\n    orderConfidentialityTags(ids: $ids) {\n      id\n    }\n  }\n": types.OrderConfidentialityTagsDocument,
    "\n  mutation DeleteConfidentialityTag($id: ID!) {\n    deleteConfidentialityTag(id: $id)\n  }\n": types.DeleteConfidentialityTagDocument,
    "\n  query AdminGroups($first: Int, $after: String, $search: String) {\n    adminGroups(first: $first, after: $after, search: $search) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          createdAt\n          userCount\n          editable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n": types.AdminGroupsDocument,
    "\n  query GroupMembers($groupId: ID!, $first: Int, $after: String) {\n    adminGroups(groupId: $groupId, first: 200) {\n      edges {\n        cursor\n        node {\n          id\n          name\n          userCount\n        }\n      }\n    }\n    adminUsers(groupId: $groupId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          disabled\n        }\n      }\n    }\n  }\n": types.GroupMembersDocument,
    "\n  mutation CreateGroup($name: String!) {\n    createGroup(name: $name) {\n      id\n      name\n      createdAt\n      userCount\n      editable\n      source {\n        id\n        name\n        type\n        isLocal\n      }\n    }\n  }\n": types.CreateGroupDocument,
    "\n  mutation RenameGroup($id: ID!, $name: String!) {\n    renameGroup(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n": types.RenameGroupDocument,
    "\n  mutation DeleteGroup($id: ID!) {\n    deleteGroup(id: $id)\n  }\n": types.DeleteGroupDocument,
    "\n  mutation AddGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    addGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n": types.AddGroupMembersDocument,
    "\n  mutation RemoveGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    removeGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n": types.RemoveGroupMembersDocument,
    "\n  query IdentityProviders {\n    identityProviders {\n      id\n      name\n      type\n      isLocal\n      enabled\n      jitUsers\n      defaultRole\n      allowedEmailDomains\n      userCount\n      config {\n        __typename\n        ... on OidcConfig {\n          issuer\n          clientId\n          scopes\n          subjectClaim\n          emailClaim\n          nameClaim\n          pictureClaim\n          requireEmailVerified\n          extraAuthParams {\n            name\n            value\n          }\n          redirectUri\n        }\n      }\n    }\n  }\n": types.IdentityProvidersDocument,
    "\n  mutation CreateIdentityProvider($input: CreateIdentityProviderInput!) {\n    createIdentityProvider(input: $input) {\n      id\n      config {\n        __typename\n        ... on OidcConfig {\n          redirectUri\n        }\n      }\n    }\n  }\n": types.CreateIdentityProviderDocument,
    "\n  mutation UpdateIdentityProvider(\n    $id: ID!\n    $input: UpdateIdentityProviderInput!\n  ) {\n    updateIdentityProvider(id: $id, input: $input) {\n      id\n    }\n  }\n": types.UpdateIdentityProviderDocument,
    "\n  mutation UpdateOidcConfig($id: ID!, $input: UpdateOidcConfigInput!) {\n    updateOidcConfig(id: $id, input: $input) {\n      id\n    }\n  }\n": types.UpdateOidcConfigDocument,
    "\n  mutation SetIdentityProviderEnabled($id: ID!, $enabled: Boolean!) {\n    setIdentityProviderEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n": types.SetIdentityProviderEnabledDocument,
    "\n  mutation DeleteIdentityProvider($id: ID!) {\n    deleteIdentityProvider(id: $id)\n  }\n": types.DeleteIdentityProviderDocument,
    "\n  mutation TestOidcDiscovery($issuer: String!) {\n    testOidcDiscovery(issuer: $issuer) {\n      ok\n      message\n      authorizationEndpoint\n      tokenEndpoint\n      scopesSupported\n      supportsPkce\n    }\n  }\n": types.TestOidcDiscoveryDocument,
    "\n  query BackgroundJobs {\n    backgroundJobs {\n      id\n      group\n      description\n      args {\n        name\n        type\n        required\n        help\n      }\n      intervalSeconds\n      nextRunAt\n      state\n      waiting\n      startedAt\n      finishedAt\n      error\n      result\n    }\n  }\n": types.BackgroundJobsDocument,
    "\n  mutation RequestJob($id: ID!, $args: Map) {\n    requestJob(id: $id, args: $args) {\n      id\n      state\n      waiting\n    }\n  }\n": types.RequestJobDocument,
    "\n  query WorkerQueues {\n    workerQueues {\n      id\n      name\n      ownerKind\n      ownerId\n      backend\n      attributes {\n        name\n        value\n      }\n      jobGroup\n      replaced\n      createdAt\n      keyFields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n    }\n  }\n": types.WorkerQueuesDocument,
    "\n  query WorkerQueueProblems {\n    workerQueues {\n      id\n      problem\n      warning\n    }\n  }\n": types.WorkerQueueProblemsDocument,
    "\n  mutation ChangeWorkerQueueKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeWorkerQueueKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n": types.ChangeWorkerQueueKeysDocument,
    "\n  mutation RemoveWorkerQueue($id: ID!, $force: Boolean!) {\n    removeWorkerQueue(id: $id, force: $force)\n  }\n": types.RemoveWorkerQueueDocument,
    "\n  query StorageBackendTypes {\n    storageBackendTypes {\n      id\n      title\n      description\n      canSetUpByHand\n      fields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n      before {\n        text\n        code\n        for\n      }\n      beforeByHand {\n        text\n        code\n        for\n      }\n      steps {\n        key\n        title\n        byHand\n      }\n    }\n  }\n": types.StorageBackendTypesDocument,
    "\n  query StorageBackends {\n    storagePools {\n      id\n      name\n      strategy\n    }\n    storageBackends {\n      id\n      pool\n      name\n      type\n      typeTitle\n      state\n      problem\n      settings {\n        name\n        value\n      }\n      secretsSet\n      byHand\n      webhook {\n        url\n        tokenCreatedAt\n        replacing\n      }\n      steps {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      teardown {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      leaves\n      stays\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n      createdAt\n    }\n  }\n": types.StorageBackendsDocument,
    "\n  subscription StorageBackendsChanged {\n    storageBackendsChanged\n  }\n": types.StorageBackendsChangedDocument,
    "\n  mutation AddStorageBackend($input: AddStorageBackendInput!) {\n    addStorageBackend(input: $input) {\n      id\n    }\n  }\n": types.AddStorageBackendDocument,
    "\n  mutation RenameStorageBackend($id: ID!, $name: String!) {\n    renameStorageBackend(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n": types.RenameStorageBackendDocument,
    "\n  mutation ReconfigureStorageBackend(\n    $id: ID!\n    $settings: [FormValueInput!]!\n    $byHand: Boolean!\n  ) {\n    reconfigureStorageBackend(id: $id, settings: $settings, byHand: $byHand) {\n      id\n    }\n  }\n": types.ReconfigureStorageBackendDocument,
    "\n  mutation CompleteStorageStep(\n    $id: ID!\n    $step: String!\n    $values: [FormValueInput!]!\n  ) {\n    completeStorageStep(id: $id, step: $step, values: $values) {\n      id\n    }\n  }\n": types.CompleteStorageStepDocument,
    "\n  mutation ChangeStorageBackendKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeStorageBackendKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n": types.ChangeStorageBackendKeysDocument,
    "\n  mutation CreateStorageWebhookToken($id: ID!) {\n    createStorageWebhookToken(id: $id)\n  }\n": types.CreateStorageWebhookTokenDocument,
    "\n  mutation RetryStorageBackend($id: ID!, $fromStep: String) {\n    retryStorageBackend(id: $id, fromStep: $fromStep) {\n      id\n    }\n  }\n": types.RetryStorageBackendDocument,
    "\n  mutation SetStorageBackendEnabled($id: ID!, $enabled: Boolean!) {\n    setStorageBackendEnabled(id: $id, enabled: $enabled) {\n      id\n      state\n    }\n  }\n": types.SetStorageBackendEnabledDocument,
    "\n  mutation MoveStorageBackendFiles($id: ID!, $to: ID!) {\n    moveStorageBackendFiles(id: $id, to: $to) {\n      id\n    }\n  }\n": types.MoveStorageBackendFilesDocument,
    "\n  mutation PauseStorageMove($id: ID!) {\n    pauseStorageMove(id: $id) {\n      id\n    }\n  }\n": types.PauseStorageMoveDocument,
    "\n  mutation ResumeStorageMove($id: ID!) {\n    resumeStorageMove(id: $id) {\n      id\n    }\n  }\n": types.ResumeStorageMoveDocument,
    "\n  mutation StopStorageMove($id: ID!) {\n    stopStorageMove(id: $id) {\n      id\n    }\n  }\n": types.StopStorageMoveDocument,
    "\n  mutation SetStoragePoolStrategy($id: ID!, $strategy: StorageStrategy!) {\n    setStoragePoolStrategy(id: $id, strategy: $strategy) {\n      id\n      strategy\n    }\n  }\n": types.SetStoragePoolStrategyDocument,
    "\n  mutation RemoveStorageBackend($id: ID!) {\n    removeStorageBackend(id: $id)\n  }\n": types.RemoveStorageBackendDocument,
    "\n  mutation RemoveStorageBackendAnyway($id: ID!) {\n    removeStorageBackendAnyway(id: $id)\n  }\n": types.RemoveStorageBackendAnywayDocument,
    "\n  query StorageSettings {\n    storageSettings {\n      privateDriveQuota\n      sharedDriveQuota\n      countVersions\n      totalUsed\n      totalQuota\n    }\n  }\n": types.StorageSettingsDocument,
    "\n  query AdminDrives($first: Int, $after: String, $search: String, $driveType: DriveType) {\n    adminDrives(first: $first, after: $after, search: $search, driveType: $driveType) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          owner {\n            id\n            name\n            email\n          }\n          limitKind\n          metadata {\n            driveType\n            storageUsed\n            versionsUsed\n            storageQuota\n            countsVersions\n          }\n        }\n      }\n    }\n  }\n": types.AdminDrivesDocument,
    "\n  mutation UpdateStorageSettings($input: StorageSettingsInput!) {\n    updateStorageSettings(input: $input) {\n      totalUsed\n    }\n  }\n": types.UpdateStorageSettingsDocument,
    "\n  mutation SetDriveLimit($driveId: ID!, $kind: DriveLimitKind!, $bytes: Int64) {\n    setDriveLimit(driveId: $driveId, kind: $kind, bytes: $bytes) {\n      id\n      limitKind\n      metadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n": types.SetDriveLimitDocument,
    "\n  query AdminUsers(\n    $first: Int\n    $after: String\n    $search: String\n    $sourceId: ID\n    $status: UserStatus\n  ) {\n    adminUsers(\n      first: $first\n      after: $after\n      search: $search\n      sourceId: $sourceId\n      status: $status\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          role\n          disabled\n          disabledAt\n          createdAt\n          editableFields\n          manageable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n": types.AdminUsersDocument,
    "\n  query AdminIdentitySources {\n    adminIdentitySources {\n      id\n      name\n      type\n      isLocal\n    }\n  }\n": types.AdminIdentitySourcesDocument,
    "\n  mutation CreateLocalUser($input: CreateLocalUserInput!) {\n    createLocalUser(input: $input) {\n      id\n    }\n  }\n": types.CreateLocalUserDocument,
    "\n  mutation UpdateUser($id: ID!, $input: UpdateUserInput!) {\n    updateUser(id: $id, input: $input) {\n      id\n      displayName\n      role\n      manageable\n      editableFields\n    }\n  }\n": types.UpdateUserDocument,
    "\n  mutation ResetLocalUserPassword($id: ID!, $password: String!) {\n    resetLocalUserPassword(id: $id, password: $password)\n  }\n": types.ResetLocalUserPasswordDocument,
    "\n  mutation SetUserDisabled($id: ID!, $disabled: Boolean!) {\n    setUserDisabled(id: $id, disabled: $disabled) {\n      id\n      disabled\n      disabledAt\n    }\n  }\n": types.SetUserDisabledDocument,
    "\n  query WorkspaceApps {\n    workspaceReady\n    workspaceApps {\n      id\n      name\n      protocol\n      url\n      enabled\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n": types.WorkspaceAppsDocument,
    "\n  mutation CreateWorkspaceApp($input: WorkspaceAppInput!) {\n    createWorkspaceApp(input: $input) {\n      id\n    }\n  }\n": types.CreateWorkspaceAppDocument,
    "\n  mutation UpdateWorkspaceApp($id: ID!, $input: WorkspaceAppInput!) {\n    updateWorkspaceApp(id: $id, input: $input) {\n      id\n      name\n      protocol\n      url\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n": types.UpdateWorkspaceAppDocument,
    "\n  mutation SetWorkspaceAppEnabled($id: ID!, $enabled: Boolean!) {\n    setWorkspaceAppEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n": types.SetWorkspaceAppEnabledDocument,
    "\n  mutation CheckWorkspaceApp($id: ID!) {\n    checkWorkspaceApp(id: $id) {\n      id\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n": types.CheckWorkspaceAppDocument,
    "\n  mutation DeleteWorkspaceApp($id: ID!) {\n    deleteWorkspaceApp(id: $id)\n  }\n": types.DeleteWorkspaceAppDocument,
    "\n  query GetDrives {\n    drives {\n      id\n      name\n      driveMetadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n": types.GetDrivesDocument,
    "\n  query CanCreateSharedDrive {\n    canCreateSharedDrive\n  }\n": types.CanCreateSharedDriveDocument,
    "\n  mutation CreateSharedDrive($name: String!) {\n    createSharedDrive(name: $name) {\n      id\n      name\n    }\n  }\n": types.CreateSharedDriveDocument,
    "\n  query PreviewItem($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ... on File {\n        workspaceApp {\n          id\n          name\n          canEdit\n        }\n      }\n    }\n  }\n": types.PreviewItemDocument,
    "\n  mutation OpenInWorkspaceApp($fileId: ID!) {\n    openInWorkspaceApp(fileId: $fileId) {\n      link\n      token\n      endsAt\n    }\n  }\n": types.OpenInWorkspaceAppDocument,
    "\n  mutation SetFolderColor($id: ID!, $color: ItemColor) {\n    setFolderColor(id: $id, color: $color) {\n      id\n      color\n    }\n  }\n": types.SetFolderColorDocument,
    "\n  query GetFolderInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n      path {\n        id\n        name\n      }\n    }\n  }\n": types.GetFolderInfoDocument,
    "\n  query GetFolderContents(\n    $folderId: ID!\n    $sort: ItemSort\n    $first: Int\n    $after: String\n  ) {\n    folderContents(\n      folderId: $folderId\n      sort: $sort\n      first: $first\n      after: $after\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          parentId\n          name\n          type\n          myCapabilities\n          createdAt\n          updatedAt\n          confidentiality {\n            id\n            name\n            description\n            color\n          }\n          ownConfidentiality {\n            id\n          }\n          ... on File {\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n          }\n          ... on Folder {\n            color\n          }\n        }\n      }\n    }\n  }\n": types.GetFolderContentsDocument,
    "\n  query RecentFiles($first: Int, $after: String) {\n    recentFiles(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          at\n          edited\n          file {\n            id\n            parentId\n            name\n            type\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n          }\n        }\n      }\n    }\n  }\n": types.RecentFilesDocument,
    "\n  query RecentlyShared($first: Int) {\n    recentlyShared(first: $first) {\n      role\n      sharedAt\n      item {\n        id\n        parentId\n        name\n        type\n        myCapabilities\n        createdAt\n        updatedAt\n        confidentiality {\n          id\n          name\n          description\n          color\n        }\n        ownConfidentiality {\n          id\n        }\n        ... on File {\n          size\n          mimeType\n          processing\n          versionId\n          hasThumbnail\n        }\n        ... on Folder {\n          color\n        }\n      }\n    }\n  }\n": types.RecentlySharedDocument,
    "\n  mutation NoteOpened($fileId: ID!) {\n    noteOpened(fileId: $fileId)\n  }\n": types.NoteOpenedDocument,
    "\n  query GetSharedWithMe($first: Int, $after: String) {\n    sharedWithMe(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          role\n          item {\n            id\n            parentId\n            name\n            type\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n            ... on File {\n              size\n              mimeType\n              processing\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n": types.GetSharedWithMeDocument,
    "\n  query GetTrash($driveId: ID!, $first: Int, $after: String) {\n    trash(driveId: $driveId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          trashedAt\n          purgeAfter\n          item {\n            id\n            name\n            type\n            myCapabilities\n            ... on File {\n              size\n              mimeType\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n": types.GetTrashDocument,
    "\n  mutation RestoreItems($ids: [ID!]!) {\n    restoreItems(ids: $ids) {\n      id\n      message\n    }\n  }\n": types.RestoreItemsDocument,
    "\n  mutation DeleteForever($ids: [ID!]!) {\n    deleteForever(ids: $ids) {\n      id\n      message\n    }\n  }\n": types.DeleteForeverDocument,
};

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 *
 *
 * @example
 * ```ts
 * const query = graphql(`query GetUser($id: ID!) { user(id: $id) { name } }`);
 * ```
 *
 * The query argument is unknown!
 * Please regenerate the types.
 */
export function graphql(source: string): unknown;

/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetAuthConfig {\n    tenantAuthConfig {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetAuthConfig {\n    tenantAuthConfig {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetSubfolders($folderId: ID!, $after: String) {\n    folderContents(\n      folderId: $folderId\n      type: FOLDER\n      sort: { field: NAME }\n      first: 100\n      after: $after\n    ) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        node {\n          id\n          name\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetSubfolders($folderId: ID!, $after: String) {\n    folderContents(\n      folderId: $folderId\n      type: FOLDER\n      sort: { field: NAME }\n      first: 100\n      after: $after\n    ) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        node {\n          id\n          name\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetConfidentiality($itemId: ID!, $tagId: ID) {\n    setConfidentiality(itemId: $itemId, tagId: $tagId) {\n      id\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n    }\n  }\n"): (typeof documents)["\n  mutation SetConfidentiality($itemId: ID!, $tagId: ID) {\n    setConfidentiality(itemId: $itemId, tagId: $tagId) {\n      id\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateFolder($parentId: ID!, $name: String!) {\n    createFolder(parentId: $parentId, name: $name) {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  mutation CreateFolder($parentId: ID!, $name: String!) {\n    createFolder(parentId: $parentId, name: $name) {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RenameItem($id: ID!, $newName: String!) {\n    renameItem(id: $id, newName: $newName) {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  mutation RenameItem($id: ID!, $newName: String!) {\n    renameItem(id: $id, newName: $newName) {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation MoveItem($id: ID!, $newParentId: ID!) {\n    moveItem(id: $id, newParentId: $newParentId) {\n      id\n      name\n      parentId\n    }\n  }\n"): (typeof documents)["\n  mutation MoveItem($id: ID!, $newParentId: ID!) {\n    moveItem(id: $id, newParentId: $newParentId) {\n      id\n      name\n      parentId\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CopyFile($fileId: ID!, $newParentId: ID!, $newName: String!) {\n    copyFile(fileId: $fileId, newParentId: $newParentId, newName: $newName) {\n      id\n      name\n      parentId\n    }\n  }\n"): (typeof documents)["\n  mutation CopyFile($fileId: ID!, $newParentId: ID!, $newName: String!) {\n    copyFile(fileId: $fileId, newParentId: $newParentId, newName: $newName) {\n      id\n      name\n      parentId\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation TrashItems($ids: [ID!]!) {\n    deleteItems(ids: $ids) {\n      id\n      message\n    }\n  }\n"): (typeof documents)["\n  mutation TrashItems($ids: [ID!]!) {\n    deleteItems(ids: $ids) {\n      id\n      message\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetItemInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      createdAt\n      updatedAt\n      path {\n        id\n        name\n      }\n      ... on File {\n        size\n        mimeType\n        processing\n        versions {\n          id\n          name\n          isCurrent\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetItemInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      createdAt\n      updatedAt\n      path {\n        id\n        name\n      }\n      ... on File {\n        size\n        mimeType\n        processing\n        versions {\n          id\n          name\n          isCurrent\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetFileVersions($id: ID!) {\n    item(id: $id) {\n      id\n      name\n      myCapabilities\n      updatedAt\n      ... on File {\n        size\n        mimeType\n        versionId\n        versions {\n          id\n          name\n          size\n          createdAt\n          isCurrent\n          replacedUnseen\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetFileVersions($id: ID!) {\n    item(id: $id) {\n      id\n      name\n      myCapabilities\n      updatedAt\n      ... on File {\n        size\n        mimeType\n        versionId\n        versions {\n          id\n          name\n          size\n          createdAt\n          isCurrent\n          replacedUnseen\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RestoreFileVersion($fileId: ID!, $versionId: ID!) {\n    restoreFileVersion(fileId: $fileId, versionId: $versionId) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation RestoreFileVersion($fileId: ID!, $versionId: ID!) {\n    restoreFileVersion(fileId: $fileId, versionId: $versionId) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RenameFileVersion($fileId: ID!, $versionId: ID!, $name: String) {\n    renameFileVersion(fileId: $fileId, versionId: $versionId, name: $name) {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  mutation RenameFileVersion($fileId: ID!, $versionId: ID!, $name: String) {\n    renameFileVersion(fileId: $fileId, versionId: $versionId, name: $name) {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteFileVersion($fileId: ID!, $versionId: ID!) {\n    deleteFileVersion(fileId: $fileId, versionId: $versionId)\n  }\n"): (typeof documents)["\n  mutation DeleteFileVersion($fileId: ID!, $versionId: ID!) {\n    deleteFileVersion(fileId: $fileId, versionId: $versionId)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ItemAccess($itemId: ID!) {\n    itemAccess(itemId: $itemId) {\n      itemId\n      inheritsPermissions\n      owner {\n        type\n        id\n        name\n        email\n        isYou\n      }\n      generalAccess {\n        level\n        role\n        noDownload\n        expiresAt\n      }\n      grants {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n      }\n      inherited {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n        inheritedFrom {\n          id\n          name\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query ItemAccess($itemId: ID!) {\n    itemAccess(itemId: $itemId) {\n      itemId\n      inheritsPermissions\n      owner {\n        type\n        id\n        name\n        email\n        isYou\n      }\n      generalAccess {\n        level\n        role\n        noDownload\n        expiresAt\n      }\n      grants {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n      }\n      inherited {\n        id\n        subjectType\n        subjectId\n        subjectName\n        role\n        noDownload\n        capabilities\n        expiresAt\n        isYou\n        inheritedFrom {\n          id\n          name\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ShareRoles($itemId: ID!) {\n    shareRoles(itemId: $itemId) {\n      role\n      label\n      description\n      capabilities\n      downloadOptional\n    }\n  }\n"): (typeof documents)["\n  query ShareRoles($itemId: ID!) {\n    shareRoles(itemId: $itemId) {\n      role\n      label\n      description\n      capabilities\n      downloadOptional\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GeneralAccessOptions($itemId: ID!) {\n    generalAccessOptions(itemId: $itemId) {\n      level\n      label\n      blurb\n      roles\n      supportsExpiry\n    }\n  }\n"): (typeof documents)["\n  query GeneralAccessOptions($itemId: ID!) {\n    generalAccessOptions(itemId: $itemId) {\n      level\n      label\n      blurb\n      roles\n      supportsExpiry\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SearchDirectory($query: String!, $first: Int, $exclude: ID) {\n    searchDirectory(\n      query: $query\n      first: $first\n      excludeAccessToItemId: $exclude\n    ) {\n      type\n      id\n      name\n      email\n    }\n  }\n"): (typeof documents)["\n  query SearchDirectory($query: String!, $first: Int, $exclude: ID) {\n    searchDirectory(\n      query: $query\n      first: $first\n      excludeAccessToItemId: $exclude\n    ) {\n      type\n      id\n      name\n      email\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ShareItem($input: ShareInput!) {\n    shareItem(input: $input) {\n      id\n      subjectType\n      subjectId\n      subjectName\n      role\n      noDownload\n      capabilities\n      expiresAt\n    }\n  }\n"): (typeof documents)["\n  mutation ShareItem($input: ShareInput!) {\n    shareItem(input: $input) {\n      id\n      subjectType\n      subjectId\n      subjectName\n      role\n      noDownload\n      capabilities\n      expiresAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RevokeAccess($grantId: ID!) {\n    revokeAccess(grantId: $grantId)\n  }\n"): (typeof documents)["\n  mutation RevokeAccess($grantId: ID!) {\n    revokeAccess(grantId: $grantId)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetGeneralAccess($input: GeneralAccessInput!) {\n    setGeneralAccess(input: $input) {\n      level\n      role\n      noDownload\n      expiresAt\n    }\n  }\n"): (typeof documents)["\n  mutation SetGeneralAccess($input: GeneralAccessInput!) {\n    setGeneralAccess(input: $input) {\n      level\n      role\n      noDownload\n      expiresAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetInheritance($itemId: ID!, $inherit: Boolean!) {\n    setInheritance(itemId: $itemId, inherit: $inherit)\n  }\n"): (typeof documents)["\n  mutation SetInheritance($itemId: ID!, $inherit: Boolean!) {\n    setInheritance(itemId: $itemId, inherit: $inherit)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Search(\n    $text: String!\n    $filter: SearchFilter\n    $currentFolderId: ID\n    $typing: Boolean!\n    $first: Int\n    $after: String\n  ) {\n    search(\n      text: $text\n      filter: $filter\n      currentFolderId: $currentFolderId\n      typing: $typing\n      first: $first\n      after: $after\n    ) {\n      narrowed\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          location {\n            id\n            name\n          }\n          item {\n            id\n            name\n            type\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ... on File {\n              mimeType\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query Search(\n    $text: String!\n    $filter: SearchFilter\n    $currentFolderId: ID\n    $typing: Boolean!\n    $first: Int\n    $after: String\n  ) {\n    search(\n      text: $text\n      filter: $filter\n      currentFolderId: $currentFolderId\n      typing: $typing\n      first: $first\n      after: $after\n    ) {\n      narrowed\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          location {\n            id\n            name\n          }\n          item {\n            id\n            name\n            type\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ... on File {\n              mimeType\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AuditLog {\n    auditLog {\n      possible\n      types {\n        id\n        name\n        description\n        fields {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n      }\n      destination {\n        type\n        settings {\n          name\n          value\n        }\n        secretsSet\n        enabled\n        lastSuccessAt\n        failingSince\n        problem\n        dropped\n        droppedFrom\n        droppedTo\n      }\n    }\n  }\n"): (typeof documents)["\n  query AuditLog {\n    auditLog {\n      possible\n      types {\n        id\n        name\n        description\n        fields {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n      }\n      destination {\n        type\n        settings {\n          name\n          value\n        }\n        secretsSet\n        enabled\n        lastSuccessAt\n        failingSince\n        problem\n        dropped\n        droppedFrom\n        droppedTo\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  subscription AuditLogChanged {\n    auditLogChanged\n  }\n"): (typeof documents)["\n  subscription AuditLogChanged {\n    auditLogChanged\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SaveAuditDestination($type: String!, $settings: [FormValueInput!]!) {\n    saveAuditDestination(type: $type, settings: $settings) {\n      type\n    }\n  }\n"): (typeof documents)["\n  mutation SaveAuditDestination($type: String!, $settings: [FormValueInput!]!) {\n    saveAuditDestination(type: $type, settings: $settings) {\n      type\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetAuditLogEnabled($enabled: Boolean!) {\n    setAuditLogEnabled(enabled: $enabled) {\n      enabled\n    }\n  }\n"): (typeof documents)["\n  mutation SetAuditLogEnabled($enabled: Boolean!) {\n    setAuditLogEnabled(enabled: $enabled) {\n      enabled\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation TestAuditLog {\n    testAuditLog\n  }\n"): (typeof documents)["\n  mutation TestAuditLog {\n    testAuditLog\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteAuditDestination {\n    deleteAuditDestination\n  }\n"): (typeof documents)["\n  mutation DeleteAuditDestination {\n    deleteAuditDestination\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query License {\n    license {\n      state\n      users\n      overLimitSince\n      locksAt\n      problem\n      installationId\n      terms {\n        id\n        customer\n        plan\n        trial\n        billing\n        maxUsers\n        paidUntil\n        endsAt\n      }\n    }\n  }\n"): (typeof documents)["\n  query License {\n    license {\n      state\n      users\n      overLimitSince\n      locksAt\n      problem\n      installationId\n      terms {\n        id\n        customer\n        plan\n        trial\n        billing\n        maxUsers\n        paidUntil\n        endsAt\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query EnterpriseAvailable {\n    enterpriseAvailable\n  }\n"): (typeof documents)["\n  query EnterpriseAvailable {\n    enterpriseAvailable\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateLicenseRequest {\n    createLicenseRequest\n  }\n"): (typeof documents)["\n  mutation CreateLicenseRequest {\n    createLicenseRequest\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation InstallLicense($text: String!) {\n    installLicense(text: $text) {\n      state\n    }\n  }\n"): (typeof documents)["\n  mutation InstallLicense($text: String!) {\n    installLicense(text: $text) {\n      state\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetIsMultiTenant {\n    serverInfo {\n      isMultiTenant\n    }\n  }\n"): (typeof documents)["\n  query GetIsMultiTenant {\n    serverInfo {\n      isMultiTenant\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetTenantAuthConfig($alias: String!) {\n    tenantAuthConfigByAlias(alias: $alias) {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetTenantAuthConfig($alias: String!) {\n    tenantAuthConfigByAlias(alias: $alias) {\n      tenantId\n      name\n      alias\n      defaultIdpId\n      providers {\n        id\n        name\n        type\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Provisioning {\n    provisioning {\n      url\n      providers {\n        id\n        name\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n        userCount\n        groupCount\n      }\n    }\n  }\n"): (typeof documents)["\n  query Provisioning {\n    provisioning {\n      url\n      providers {\n        id\n        name\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n        userCount\n        groupCount\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateProvisioningToken($providerId: ID!) {\n    createProvisioningToken(providerId: $providerId) {\n      token\n      provider {\n        id\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n      }\n    }\n  }\n"): (typeof documents)["\n  mutation CreateProvisioningToken($providerId: ID!) {\n    createProvisioningToken(providerId: $providerId) {\n      token\n      provider {\n        id\n        enabled\n        tokenPrefix\n        tokenCreatedAt\n        lastUsedAt\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DisableProvisioning($providerId: ID!) {\n    disableProvisioning(providerId: $providerId) {\n      id\n      enabled\n      tokenPrefix\n      tokenCreatedAt\n      lastUsedAt\n    }\n  }\n"): (typeof documents)["\n  mutation DisableProvisioning($providerId: ID!) {\n    disableProvisioning(providerId: $providerId) {\n      id\n      enabled\n      tokenPrefix\n      tokenCreatedAt\n      lastUsedAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query NewSamlProvider {\n    newSamlProvider {\n      id\n      entityId\n      acsUrl\n    }\n  }\n"): (typeof documents)["\n  query NewSamlProvider {\n    newSamlProvider {\n      id\n      entityId\n      acsUrl\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query SamlConnection($id: ID!) {\n    samlConnection(providerId: $id) {\n      serviceProvider {\n        id\n        entityId\n        acsUrl\n      }\n      metadataUrl\n      metadata {\n        entityId\n        signInUrl\n        expiresAt\n      }\n      attributes {\n        subject\n        email\n        name\n      }\n    }\n  }\n"): (typeof documents)["\n  query SamlConnection($id: ID!) {\n    samlConnection(providerId: $id) {\n      serviceProvider {\n        id\n        entityId\n        acsUrl\n      }\n      metadataUrl\n      metadata {\n        entityId\n        signInUrl\n        expiresAt\n      }\n      attributes {\n        subject\n        email\n        name\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CheckSamlMetadata($metadata: SamlMetadataInput!) {\n    checkSamlMetadata(metadata: $metadata) {\n      entityId\n      signInUrl\n      expiresAt\n    }\n  }\n"): (typeof documents)["\n  mutation CheckSamlMetadata($metadata: SamlMetadataInput!) {\n    checkSamlMetadata(metadata: $metadata) {\n      entityId\n      signInUrl\n      expiresAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateSamlProvider($input: CreateSamlProviderInput!) {\n    createSamlProvider(input: $input)\n  }\n"): (typeof documents)["\n  mutation CreateSamlProvider($input: CreateSamlProviderInput!) {\n    createSamlProvider(input: $input)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateSamlConnection(\n    $id: ID!\n    $metadata: SamlMetadataInput\n    $attributes: SamlAttributesInput!\n  ) {\n    updateSamlConnection(\n      providerId: $id\n      metadata: $metadata\n      attributes: $attributes\n    ) {\n      metadataUrl\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateSamlConnection(\n    $id: ID!\n    $metadata: SamlMetadataInput\n    $attributes: SamlAttributesInput!\n  ) {\n    updateSamlConnection(\n      providerId: $id\n      metadata: $metadata\n      attributes: $attributes\n    ) {\n      metadataUrl\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query DeduplicationScope {\n    deduplicationScope\n  }\n"): (typeof documents)["\n  query DeduplicationScope {\n    deduplicationScope\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetDeduplicationScope($scope: DeduplicationScope!) {\n    setDeduplicationScope(scope: $scope)\n  }\n"): (typeof documents)["\n  mutation SetDeduplicationScope($scope: DeduplicationScope!) {\n    setDeduplicationScope(scope: $scope)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantStorage {\n    storagePools {\n      id\n      name\n    }\n    tenantStorage {\n      tenantId\n      tenantName\n      pool\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n    }\n  }\n"): (typeof documents)["\n  query TenantStorage {\n    storagePools {\n      id\n      name\n    }\n    tenantStorage {\n      tenantId\n      tenantName\n      pool\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query TenantNames {\n    tenants {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  query TenantNames {\n    tenants {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  subscription TenantStorageChanged {\n    storageBackendsChanged\n  }\n"): (typeof documents)["\n  subscription TenantStorageChanged {\n    storageBackendsChanged\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AddStoragePool($name: String!) {\n    addStoragePool(name: $name) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation AddStoragePool($name: String!) {\n    addStoragePool(name: $name) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RenameStoragePool($id: ID!, $name: String!) {\n    renameStoragePool(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  mutation RenameStoragePool($id: ID!, $name: String!) {\n    renameStoragePool(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveStoragePool($id: ID!) {\n    removeStoragePool(id: $id)\n  }\n"): (typeof documents)["\n  mutation RemoveStoragePool($id: ID!) {\n    removeStoragePool(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetStorageBackendPool($id: ID!, $pool: ID!) {\n    setStorageBackendPool(id: $id, pool: $pool) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation SetStorageBackendPool($id: ID!, $pool: ID!) {\n    setStorageBackendPool(id: $id, pool: $pool) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetTenantStoragePool($tenantId: ID!, $pool: ID!) {\n    setTenantStoragePool(tenantId: $tenantId, pool: $pool) {\n      tenantId\n    }\n  }\n"): (typeof documents)["\n  mutation SetTenantStoragePool($tenantId: ID!, $pool: ID!) {\n    setTenantStoragePool(tenantId: $tenantId, pool: $pool) {\n      tenantId\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PauseTenantStorageMove($tenantId: ID!) {\n    pauseTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n"): (typeof documents)["\n  mutation PauseTenantStorageMove($tenantId: ID!) {\n    pauseTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ResumeTenantStorageMove($tenantId: ID!) {\n    resumeTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n"): (typeof documents)["\n  mutation ResumeTenantStorageMove($tenantId: ID!) {\n    resumeTenantStorageMove(tenantId: $tenantId) {\n      tenantId\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query Tenants {\n    tenants {\n      id\n      alias\n      name\n      isNative\n      createdAt\n      userCount\n      storageUsed\n      storageLimit\n    }\n  }\n"): (typeof documents)["\n  query Tenants {\n    tenants {\n      id\n      alias\n      name\n      isNative\n      createdAt\n      userCount\n      storageUsed\n      storageLimit\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateTenant($input: CreateTenantInput!) {\n    createTenant(input: $input) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation CreateTenant($input: CreateTenantInput!) {\n    createTenant(input: $input) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateTenant($id: ID!, $name: String!, $storageLimit: Int64) {\n    updateTenant(id: $id, name: $name, storageLimit: $storageLimit) {\n      id\n      name\n      storageLimit\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateTenant($id: ID!, $name: String!, $storageLimit: Int64) {\n    updateTenant(id: $id, name: $name, storageLimit: $storageLimit) {\n      id\n      name\n      storageLimit\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetMe {\n    me {\n      userId\n      tenantId\n      tenantName\n      email\n      displayName\n      role\n      permissions\n      assignableRoles\n    }\n  }\n"): (typeof documents)["\n  query GetMe {\n    me {\n      userId\n      tenantId\n      tenantName\n      email\n      displayName\n      role\n      permissions\n      assignableRoles\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query ConfidentialityTags {\n    confidentialityTags {\n      id\n      name\n      description\n      color\n    }\n  }\n"): (typeof documents)["\n  query ConfidentialityTags {\n    confidentialityTags {\n      id\n      name\n      description\n      color\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  subscription RootsChanged($rootIds: [ID!]!) {\n    rootsChanged(rootIds: $rootIds)\n  }\n"): (typeof documents)["\n  subscription RootsChanged($rootIds: [ID!]!) {\n    rootsChanged(rootIds: $rootIds)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateConfidentialityTag($input: ConfidentialityTagInput!) {\n    createConfidentialityTag(input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n"): (typeof documents)["\n  mutation CreateConfidentialityTag($input: ConfidentialityTagInput!) {\n    createConfidentialityTag(input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateConfidentialityTag($id: ID!, $input: ConfidentialityTagInput!) {\n    updateConfidentialityTag(id: $id, input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateConfidentialityTag($id: ID!, $input: ConfidentialityTagInput!) {\n    updateConfidentialityTag(id: $id, input: $input) {\n      id\n      name\n      description\n      color\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation OrderConfidentialityTags($ids: [ID!]!) {\n    orderConfidentialityTags(ids: $ids) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation OrderConfidentialityTags($ids: [ID!]!) {\n    orderConfidentialityTags(ids: $ids) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteConfidentialityTag($id: ID!) {\n    deleteConfidentialityTag(id: $id)\n  }\n"): (typeof documents)["\n  mutation DeleteConfidentialityTag($id: ID!) {\n    deleteConfidentialityTag(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AdminGroups($first: Int, $after: String, $search: String) {\n    adminGroups(first: $first, after: $after, search: $search) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          createdAt\n          userCount\n          editable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query AdminGroups($first: Int, $after: String, $search: String) {\n    adminGroups(first: $first, after: $after, search: $search) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          createdAt\n          userCount\n          editable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GroupMembers($groupId: ID!, $first: Int, $after: String) {\n    adminGroups(groupId: $groupId, first: 200) {\n      edges {\n        cursor\n        node {\n          id\n          name\n          userCount\n        }\n      }\n    }\n    adminUsers(groupId: $groupId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          disabled\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query GroupMembers($groupId: ID!, $first: Int, $after: String) {\n    adminGroups(groupId: $groupId, first: 200) {\n      edges {\n        cursor\n        node {\n          id\n          name\n          userCount\n        }\n      }\n    }\n    adminUsers(groupId: $groupId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          disabled\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateGroup($name: String!) {\n    createGroup(name: $name) {\n      id\n      name\n      createdAt\n      userCount\n      editable\n      source {\n        id\n        name\n        type\n        isLocal\n      }\n    }\n  }\n"): (typeof documents)["\n  mutation CreateGroup($name: String!) {\n    createGroup(name: $name) {\n      id\n      name\n      createdAt\n      userCount\n      editable\n      source {\n        id\n        name\n        type\n        isLocal\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RenameGroup($id: ID!, $name: String!) {\n    renameGroup(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  mutation RenameGroup($id: ID!, $name: String!) {\n    renameGroup(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteGroup($id: ID!) {\n    deleteGroup(id: $id)\n  }\n"): (typeof documents)["\n  mutation DeleteGroup($id: ID!) {\n    deleteGroup(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AddGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    addGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n"): (typeof documents)["\n  mutation AddGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    addGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    removeGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n"): (typeof documents)["\n  mutation RemoveGroupMembers($id: ID!, $members: GroupMembersInput!) {\n    removeGroupMembers(id: $id, members: $members) {\n      id\n      userCount\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query IdentityProviders {\n    identityProviders {\n      id\n      name\n      type\n      isLocal\n      enabled\n      jitUsers\n      defaultRole\n      allowedEmailDomains\n      userCount\n      config {\n        __typename\n        ... on OidcConfig {\n          issuer\n          clientId\n          scopes\n          subjectClaim\n          emailClaim\n          nameClaim\n          pictureClaim\n          requireEmailVerified\n          extraAuthParams {\n            name\n            value\n          }\n          redirectUri\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query IdentityProviders {\n    identityProviders {\n      id\n      name\n      type\n      isLocal\n      enabled\n      jitUsers\n      defaultRole\n      allowedEmailDomains\n      userCount\n      config {\n        __typename\n        ... on OidcConfig {\n          issuer\n          clientId\n          scopes\n          subjectClaim\n          emailClaim\n          nameClaim\n          pictureClaim\n          requireEmailVerified\n          extraAuthParams {\n            name\n            value\n          }\n          redirectUri\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateIdentityProvider($input: CreateIdentityProviderInput!) {\n    createIdentityProvider(input: $input) {\n      id\n      config {\n        __typename\n        ... on OidcConfig {\n          redirectUri\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  mutation CreateIdentityProvider($input: CreateIdentityProviderInput!) {\n    createIdentityProvider(input: $input) {\n      id\n      config {\n        __typename\n        ... on OidcConfig {\n          redirectUri\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateIdentityProvider(\n    $id: ID!\n    $input: UpdateIdentityProviderInput!\n  ) {\n    updateIdentityProvider(id: $id, input: $input) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateIdentityProvider(\n    $id: ID!\n    $input: UpdateIdentityProviderInput!\n  ) {\n    updateIdentityProvider(id: $id, input: $input) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateOidcConfig($id: ID!, $input: UpdateOidcConfigInput!) {\n    updateOidcConfig(id: $id, input: $input) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateOidcConfig($id: ID!, $input: UpdateOidcConfigInput!) {\n    updateOidcConfig(id: $id, input: $input) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetIdentityProviderEnabled($id: ID!, $enabled: Boolean!) {\n    setIdentityProviderEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n"): (typeof documents)["\n  mutation SetIdentityProviderEnabled($id: ID!, $enabled: Boolean!) {\n    setIdentityProviderEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteIdentityProvider($id: ID!) {\n    deleteIdentityProvider(id: $id)\n  }\n"): (typeof documents)["\n  mutation DeleteIdentityProvider($id: ID!) {\n    deleteIdentityProvider(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation TestOidcDiscovery($issuer: String!) {\n    testOidcDiscovery(issuer: $issuer) {\n      ok\n      message\n      authorizationEndpoint\n      tokenEndpoint\n      scopesSupported\n      supportsPkce\n    }\n  }\n"): (typeof documents)["\n  mutation TestOidcDiscovery($issuer: String!) {\n    testOidcDiscovery(issuer: $issuer) {\n      ok\n      message\n      authorizationEndpoint\n      tokenEndpoint\n      scopesSupported\n      supportsPkce\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query BackgroundJobs {\n    backgroundJobs {\n      id\n      group\n      description\n      args {\n        name\n        type\n        required\n        help\n      }\n      intervalSeconds\n      nextRunAt\n      state\n      waiting\n      startedAt\n      finishedAt\n      error\n      result\n    }\n  }\n"): (typeof documents)["\n  query BackgroundJobs {\n    backgroundJobs {\n      id\n      group\n      description\n      args {\n        name\n        type\n        required\n        help\n      }\n      intervalSeconds\n      nextRunAt\n      state\n      waiting\n      startedAt\n      finishedAt\n      error\n      result\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RequestJob($id: ID!, $args: Map) {\n    requestJob(id: $id, args: $args) {\n      id\n      state\n      waiting\n    }\n  }\n"): (typeof documents)["\n  mutation RequestJob($id: ID!, $args: Map) {\n    requestJob(id: $id, args: $args) {\n      id\n      state\n      waiting\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query WorkerQueues {\n    workerQueues {\n      id\n      name\n      ownerKind\n      ownerId\n      backend\n      attributes {\n        name\n        value\n      }\n      jobGroup\n      replaced\n      createdAt\n      keyFields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n    }\n  }\n"): (typeof documents)["\n  query WorkerQueues {\n    workerQueues {\n      id\n      name\n      ownerKind\n      ownerId\n      backend\n      attributes {\n        name\n        value\n      }\n      jobGroup\n      replaced\n      createdAt\n      keyFields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query WorkerQueueProblems {\n    workerQueues {\n      id\n      problem\n      warning\n    }\n  }\n"): (typeof documents)["\n  query WorkerQueueProblems {\n    workerQueues {\n      id\n      problem\n      warning\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ChangeWorkerQueueKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeWorkerQueueKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation ChangeWorkerQueueKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeWorkerQueueKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveWorkerQueue($id: ID!, $force: Boolean!) {\n    removeWorkerQueue(id: $id, force: $force)\n  }\n"): (typeof documents)["\n  mutation RemoveWorkerQueue($id: ID!, $force: Boolean!) {\n    removeWorkerQueue(id: $id, force: $force)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query StorageBackendTypes {\n    storageBackendTypes {\n      id\n      title\n      description\n      canSetUpByHand\n      fields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n      before {\n        text\n        code\n        for\n      }\n      beforeByHand {\n        text\n        code\n        for\n      }\n      steps {\n        key\n        title\n        byHand\n      }\n    }\n  }\n"): (typeof documents)["\n  query StorageBackendTypes {\n    storageBackendTypes {\n      id\n      title\n      description\n      canSetUpByHand\n      fields {\n        name\n        label\n        help\n        info\n        kind\n        required\n        example\n        choices {\n          value\n          label\n        }\n        onlyIf {\n          name\n          value\n        }\n        isKey\n      }\n      before {\n        text\n        code\n        for\n      }\n      beforeByHand {\n        text\n        code\n        for\n      }\n      steps {\n        key\n        title\n        byHand\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query StorageBackends {\n    storagePools {\n      id\n      name\n      strategy\n    }\n    storageBackends {\n      id\n      pool\n      name\n      type\n      typeTitle\n      state\n      problem\n      settings {\n        name\n        value\n      }\n      secretsSet\n      byHand\n      webhook {\n        url\n        tokenCreatedAt\n        replacing\n      }\n      steps {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      teardown {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      leaves\n      stays\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n      createdAt\n    }\n  }\n"): (typeof documents)["\n  query StorageBackends {\n    storagePools {\n      id\n      name\n      strategy\n    }\n    storageBackends {\n      id\n      pool\n      name\n      type\n      typeTitle\n      state\n      problem\n      settings {\n        name\n        value\n      }\n      secretsSet\n      byHand\n      webhook {\n        url\n        tokenCreatedAt\n        replacing\n      }\n      steps {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      teardown {\n        key\n        title\n        webhook\n        state\n        message\n        warnings\n        startedAt\n        endedAt\n        waitsUntil\n        instructions {\n          text\n          code\n          for\n        }\n        enter {\n          name\n          label\n          help\n          info\n          kind\n          required\n          example\n          choices {\n            value\n            label\n          }\n          onlyIf {\n            name\n            value\n          }\n          isKey\n        }\n        entered {\n          name\n          value\n        }\n      }\n      leaves\n      stays\n      move {\n        to\n        state\n        progress\n        waitsUntil\n        size\n        unreadable\n        problem\n        retryAt\n        startedAt\n      }\n      createdAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  subscription StorageBackendsChanged {\n    storageBackendsChanged\n  }\n"): (typeof documents)["\n  subscription StorageBackendsChanged {\n    storageBackendsChanged\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation AddStorageBackend($input: AddStorageBackendInput!) {\n    addStorageBackend(input: $input) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation AddStorageBackend($input: AddStorageBackendInput!) {\n    addStorageBackend(input: $input) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RenameStorageBackend($id: ID!, $name: String!) {\n    renameStorageBackend(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  mutation RenameStorageBackend($id: ID!, $name: String!) {\n    renameStorageBackend(id: $id, name: $name) {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ReconfigureStorageBackend(\n    $id: ID!\n    $settings: [FormValueInput!]!\n    $byHand: Boolean!\n  ) {\n    reconfigureStorageBackend(id: $id, settings: $settings, byHand: $byHand) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation ReconfigureStorageBackend(\n    $id: ID!\n    $settings: [FormValueInput!]!\n    $byHand: Boolean!\n  ) {\n    reconfigureStorageBackend(id: $id, settings: $settings, byHand: $byHand) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CompleteStorageStep(\n    $id: ID!\n    $step: String!\n    $values: [FormValueInput!]!\n  ) {\n    completeStorageStep(id: $id, step: $step, values: $values) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation CompleteStorageStep(\n    $id: ID!\n    $step: String!\n    $values: [FormValueInput!]!\n  ) {\n    completeStorageStep(id: $id, step: $step, values: $values) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ChangeStorageBackendKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeStorageBackendKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation ChangeStorageBackendKeys($id: ID!, $keys: [FormValueInput!]!) {\n    changeStorageBackendKeys(id: $id, keys: $keys) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateStorageWebhookToken($id: ID!) {\n    createStorageWebhookToken(id: $id)\n  }\n"): (typeof documents)["\n  mutation CreateStorageWebhookToken($id: ID!) {\n    createStorageWebhookToken(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RetryStorageBackend($id: ID!, $fromStep: String) {\n    retryStorageBackend(id: $id, fromStep: $fromStep) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation RetryStorageBackend($id: ID!, $fromStep: String) {\n    retryStorageBackend(id: $id, fromStep: $fromStep) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetStorageBackendEnabled($id: ID!, $enabled: Boolean!) {\n    setStorageBackendEnabled(id: $id, enabled: $enabled) {\n      id\n      state\n    }\n  }\n"): (typeof documents)["\n  mutation SetStorageBackendEnabled($id: ID!, $enabled: Boolean!) {\n    setStorageBackendEnabled(id: $id, enabled: $enabled) {\n      id\n      state\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation MoveStorageBackendFiles($id: ID!, $to: ID!) {\n    moveStorageBackendFiles(id: $id, to: $to) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation MoveStorageBackendFiles($id: ID!, $to: ID!) {\n    moveStorageBackendFiles(id: $id, to: $to) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation PauseStorageMove($id: ID!) {\n    pauseStorageMove(id: $id) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation PauseStorageMove($id: ID!) {\n    pauseStorageMove(id: $id) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ResumeStorageMove($id: ID!) {\n    resumeStorageMove(id: $id) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation ResumeStorageMove($id: ID!) {\n    resumeStorageMove(id: $id) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation StopStorageMove($id: ID!) {\n    stopStorageMove(id: $id) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation StopStorageMove($id: ID!) {\n    stopStorageMove(id: $id) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetStoragePoolStrategy($id: ID!, $strategy: StorageStrategy!) {\n    setStoragePoolStrategy(id: $id, strategy: $strategy) {\n      id\n      strategy\n    }\n  }\n"): (typeof documents)["\n  mutation SetStoragePoolStrategy($id: ID!, $strategy: StorageStrategy!) {\n    setStoragePoolStrategy(id: $id, strategy: $strategy) {\n      id\n      strategy\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveStorageBackend($id: ID!) {\n    removeStorageBackend(id: $id)\n  }\n"): (typeof documents)["\n  mutation RemoveStorageBackend($id: ID!) {\n    removeStorageBackend(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RemoveStorageBackendAnyway($id: ID!) {\n    removeStorageBackendAnyway(id: $id)\n  }\n"): (typeof documents)["\n  mutation RemoveStorageBackendAnyway($id: ID!) {\n    removeStorageBackendAnyway(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query StorageSettings {\n    storageSettings {\n      privateDriveQuota\n      sharedDriveQuota\n      countVersions\n      totalUsed\n      totalQuota\n    }\n  }\n"): (typeof documents)["\n  query StorageSettings {\n    storageSettings {\n      privateDriveQuota\n      sharedDriveQuota\n      countVersions\n      totalUsed\n      totalQuota\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AdminDrives($first: Int, $after: String, $search: String, $driveType: DriveType) {\n    adminDrives(first: $first, after: $after, search: $search, driveType: $driveType) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          owner {\n            id\n            name\n            email\n          }\n          limitKind\n          metadata {\n            driveType\n            storageUsed\n            versionsUsed\n            storageQuota\n            countsVersions\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query AdminDrives($first: Int, $after: String, $search: String, $driveType: DriveType) {\n    adminDrives(first: $first, after: $after, search: $search, driveType: $driveType) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          name\n          owner {\n            id\n            name\n            email\n          }\n          limitKind\n          metadata {\n            driveType\n            storageUsed\n            versionsUsed\n            storageQuota\n            countsVersions\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateStorageSettings($input: StorageSettingsInput!) {\n    updateStorageSettings(input: $input) {\n      totalUsed\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateStorageSettings($input: StorageSettingsInput!) {\n    updateStorageSettings(input: $input) {\n      totalUsed\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetDriveLimit($driveId: ID!, $kind: DriveLimitKind!, $bytes: Int64) {\n    setDriveLimit(driveId: $driveId, kind: $kind, bytes: $bytes) {\n      id\n      limitKind\n      metadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n"): (typeof documents)["\n  mutation SetDriveLimit($driveId: ID!, $kind: DriveLimitKind!, $bytes: Int64) {\n    setDriveLimit(driveId: $driveId, kind: $kind, bytes: $bytes) {\n      id\n      limitKind\n      metadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AdminUsers(\n    $first: Int\n    $after: String\n    $search: String\n    $sourceId: ID\n    $status: UserStatus\n  ) {\n    adminUsers(\n      first: $first\n      after: $after\n      search: $search\n      sourceId: $sourceId\n      status: $status\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          role\n          disabled\n          disabledAt\n          createdAt\n          editableFields\n          manageable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query AdminUsers(\n    $first: Int\n    $after: String\n    $search: String\n    $sourceId: ID\n    $status: UserStatus\n  ) {\n    adminUsers(\n      first: $first\n      after: $after\n      search: $search\n      sourceId: $sourceId\n      status: $status\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          email\n          displayName\n          role\n          disabled\n          disabledAt\n          createdAt\n          editableFields\n          manageable\n          source {\n            id\n            name\n            type\n            isLocal\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query AdminIdentitySources {\n    adminIdentitySources {\n      id\n      name\n      type\n      isLocal\n    }\n  }\n"): (typeof documents)["\n  query AdminIdentitySources {\n    adminIdentitySources {\n      id\n      name\n      type\n      isLocal\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateLocalUser($input: CreateLocalUserInput!) {\n    createLocalUser(input: $input) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation CreateLocalUser($input: CreateLocalUserInput!) {\n    createLocalUser(input: $input) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateUser($id: ID!, $input: UpdateUserInput!) {\n    updateUser(id: $id, input: $input) {\n      id\n      displayName\n      role\n      manageable\n      editableFields\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateUser($id: ID!, $input: UpdateUserInput!) {\n    updateUser(id: $id, input: $input) {\n      id\n      displayName\n      role\n      manageable\n      editableFields\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation ResetLocalUserPassword($id: ID!, $password: String!) {\n    resetLocalUserPassword(id: $id, password: $password)\n  }\n"): (typeof documents)["\n  mutation ResetLocalUserPassword($id: ID!, $password: String!) {\n    resetLocalUserPassword(id: $id, password: $password)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetUserDisabled($id: ID!, $disabled: Boolean!) {\n    setUserDisabled(id: $id, disabled: $disabled) {\n      id\n      disabled\n      disabledAt\n    }\n  }\n"): (typeof documents)["\n  mutation SetUserDisabled($id: ID!, $disabled: Boolean!) {\n    setUserDisabled(id: $id, disabled: $disabled) {\n      id\n      disabled\n      disabledAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query WorkspaceApps {\n    workspaceReady\n    workspaceApps {\n      id\n      name\n      protocol\n      url\n      enabled\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n"): (typeof documents)["\n  query WorkspaceApps {\n    workspaceReady\n    workspaceApps {\n      id\n      name\n      protocol\n      url\n      enabled\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateWorkspaceApp($input: WorkspaceAppInput!) {\n    createWorkspaceApp(input: $input) {\n      id\n    }\n  }\n"): (typeof documents)["\n  mutation CreateWorkspaceApp($input: WorkspaceAppInput!) {\n    createWorkspaceApp(input: $input) {\n      id\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation UpdateWorkspaceApp($id: ID!, $input: WorkspaceAppInput!) {\n    updateWorkspaceApp(id: $id, input: $input) {\n      id\n      name\n      protocol\n      url\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n"): (typeof documents)["\n  mutation UpdateWorkspaceApp($id: ID!, $input: WorkspaceAppInput!) {\n    updateWorkspaceApp(id: $id, input: $input) {\n      id\n      name\n      protocol\n      url\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetWorkspaceAppEnabled($id: ID!, $enabled: Boolean!) {\n    setWorkspaceAppEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n"): (typeof documents)["\n  mutation SetWorkspaceAppEnabled($id: ID!, $enabled: Boolean!) {\n    setWorkspaceAppEnabled(id: $id, enabled: $enabled) {\n      id\n      enabled\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CheckWorkspaceApp($id: ID!) {\n    checkWorkspaceApp(id: $id) {\n      id\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n"): (typeof documents)["\n  mutation CheckWorkspaceApp($id: ID!) {\n    checkWorkspaceApp(id: $id) {\n      id\n      fileTypes {\n        extension\n        canEdit\n      }\n      fileTypesReadAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteWorkspaceApp($id: ID!) {\n    deleteWorkspaceApp(id: $id)\n  }\n"): (typeof documents)["\n  mutation DeleteWorkspaceApp($id: ID!) {\n    deleteWorkspaceApp(id: $id)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetDrives {\n    drives {\n      id\n      name\n      driveMetadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetDrives {\n    drives {\n      id\n      name\n      driveMetadata {\n        driveType\n        storageUsed\n        versionsUsed\n        storageQuota\n        countsVersions\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query CanCreateSharedDrive {\n    canCreateSharedDrive\n  }\n"): (typeof documents)["\n  query CanCreateSharedDrive {\n    canCreateSharedDrive\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation CreateSharedDrive($name: String!) {\n    createSharedDrive(name: $name) {\n      id\n      name\n    }\n  }\n"): (typeof documents)["\n  mutation CreateSharedDrive($name: String!) {\n    createSharedDrive(name: $name) {\n      id\n      name\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query PreviewItem($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ... on File {\n        workspaceApp {\n          id\n          name\n          canEdit\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query PreviewItem($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ... on File {\n        workspaceApp {\n          id\n          name\n          canEdit\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation OpenInWorkspaceApp($fileId: ID!) {\n    openInWorkspaceApp(fileId: $fileId) {\n      link\n      token\n      endsAt\n    }\n  }\n"): (typeof documents)["\n  mutation OpenInWorkspaceApp($fileId: ID!) {\n    openInWorkspaceApp(fileId: $fileId) {\n      link\n      token\n      endsAt\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation SetFolderColor($id: ID!, $color: ItemColor) {\n    setFolderColor(id: $id, color: $color) {\n      id\n      color\n    }\n  }\n"): (typeof documents)["\n  mutation SetFolderColor($id: ID!, $color: ItemColor) {\n    setFolderColor(id: $id, color: $color) {\n      id\n      color\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetFolderInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n      path {\n        id\n        name\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetFolderInfo($id: ID!) {\n    item(id: $id) {\n      id\n      parentId\n      name\n      type\n      myCapabilities\n      confidentiality {\n        id\n        name\n        description\n        color\n      }\n      ownConfidentiality {\n        id\n      }\n      path {\n        id\n        name\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetFolderContents(\n    $folderId: ID!\n    $sort: ItemSort\n    $first: Int\n    $after: String\n  ) {\n    folderContents(\n      folderId: $folderId\n      sort: $sort\n      first: $first\n      after: $after\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          parentId\n          name\n          type\n          myCapabilities\n          createdAt\n          updatedAt\n          confidentiality {\n            id\n            name\n            description\n            color\n          }\n          ownConfidentiality {\n            id\n          }\n          ... on File {\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n          }\n          ... on Folder {\n            color\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetFolderContents(\n    $folderId: ID!\n    $sort: ItemSort\n    $first: Int\n    $after: String\n  ) {\n    folderContents(\n      folderId: $folderId\n      sort: $sort\n      first: $first\n      after: $after\n    ) {\n      totalCount\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          id\n          parentId\n          name\n          type\n          myCapabilities\n          createdAt\n          updatedAt\n          confidentiality {\n            id\n            name\n            description\n            color\n          }\n          ownConfidentiality {\n            id\n          }\n          ... on File {\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n          }\n          ... on Folder {\n            color\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query RecentFiles($first: Int, $after: String) {\n    recentFiles(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          at\n          edited\n          file {\n            id\n            parentId\n            name\n            type\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query RecentFiles($first: Int, $after: String) {\n    recentFiles(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          at\n          edited\n          file {\n            id\n            parentId\n            name\n            type\n            size\n            mimeType\n            processing\n            versionId\n            hasThumbnail\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query RecentlyShared($first: Int) {\n    recentlyShared(first: $first) {\n      role\n      sharedAt\n      item {\n        id\n        parentId\n        name\n        type\n        myCapabilities\n        createdAt\n        updatedAt\n        confidentiality {\n          id\n          name\n          description\n          color\n        }\n        ownConfidentiality {\n          id\n        }\n        ... on File {\n          size\n          mimeType\n          processing\n          versionId\n          hasThumbnail\n        }\n        ... on Folder {\n          color\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query RecentlyShared($first: Int) {\n    recentlyShared(first: $first) {\n      role\n      sharedAt\n      item {\n        id\n        parentId\n        name\n        type\n        myCapabilities\n        createdAt\n        updatedAt\n        confidentiality {\n          id\n          name\n          description\n          color\n        }\n        ownConfidentiality {\n          id\n        }\n        ... on File {\n          size\n          mimeType\n          processing\n          versionId\n          hasThumbnail\n        }\n        ... on Folder {\n          color\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation NoteOpened($fileId: ID!) {\n    noteOpened(fileId: $fileId)\n  }\n"): (typeof documents)["\n  mutation NoteOpened($fileId: ID!) {\n    noteOpened(fileId: $fileId)\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetSharedWithMe($first: Int, $after: String) {\n    sharedWithMe(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          role\n          item {\n            id\n            parentId\n            name\n            type\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n            ... on File {\n              size\n              mimeType\n              processing\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetSharedWithMe($first: Int, $after: String) {\n    sharedWithMe(first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          role\n          item {\n            id\n            parentId\n            name\n            type\n            myCapabilities\n            createdAt\n            updatedAt\n            confidentiality {\n              id\n              name\n              description\n              color\n            }\n            ownConfidentiality {\n              id\n            }\n            ... on File {\n              size\n              mimeType\n              processing\n              versionId\n              hasThumbnail\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  query GetTrash($driveId: ID!, $first: Int, $after: String) {\n    trash(driveId: $driveId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          trashedAt\n          purgeAfter\n          item {\n            id\n            name\n            type\n            myCapabilities\n            ... on File {\n              size\n              mimeType\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n"): (typeof documents)["\n  query GetTrash($driveId: ID!, $first: Int, $after: String) {\n    trash(driveId: $driveId, first: $first, after: $after) {\n      pageInfo {\n        hasNextPage\n        endCursor\n      }\n      edges {\n        cursor\n        node {\n          trashedAt\n          purgeAfter\n          item {\n            id\n            name\n            type\n            myCapabilities\n            ... on File {\n              size\n              mimeType\n            }\n            ... on Folder {\n              color\n            }\n          }\n        }\n      }\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation RestoreItems($ids: [ID!]!) {\n    restoreItems(ids: $ids) {\n      id\n      message\n    }\n  }\n"): (typeof documents)["\n  mutation RestoreItems($ids: [ID!]!) {\n    restoreItems(ids: $ids) {\n      id\n      message\n    }\n  }\n"];
/**
 * The graphql function is used to parse GraphQL queries into a document that can be used by GraphQL clients.
 */
export function graphql(source: "\n  mutation DeleteForever($ids: [ID!]!) {\n    deleteForever(ids: $ids) {\n      id\n      message\n    }\n  }\n"): (typeof documents)["\n  mutation DeleteForever($ids: [ID!]!) {\n    deleteForever(ids: $ids) {\n      id\n      message\n    }\n  }\n"];

export function graphql(source: string) {
  return (documents as any)[source] ?? {};
}

export type DocumentType<TDocumentNode extends DocumentNode<any, any>> = TDocumentNode extends DocumentNode<  infer TType,  any>  ? TType  : never;