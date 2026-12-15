}
	}
	// Only now, with every child confirmed closed, spend a timeline read:
	// a parent a person reopened after a hive auto-close stays open.
	if ParseBundleDirective(in.Body) == BundleDirectiveConsolidate && in.Body == "" {
		if logger != nil {
			logger.Debug("issue stage labels: decomposed parent not auto-closed, empty bundle body", "repo", in.Repo, "issue", in.Number)
		}
		return false
	}
	if by, kept := c.parentKeptOpenBy(ctx, owner, name, in.Number, logger); kept || by != "" {