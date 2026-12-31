{
  buildGo127Module,
  lib,
}:
buildGo127Module {
  pname = "review-helper";
  version = "0.1.0";

  __structuredAttrs = true;

  src = lib.fileset.toSource {
    root = ../../.;
    fileset = lib.fileset.unions [
      ../../go.mod
      ../../internal/reviewmeta
      ../../internal/shellwords
      ./.
    ];
  };

  vendorHash = null;

  subPackages = [ "pkgs/review-helper" ];

  env.CGO_ENABLED = "0";

  # Do not wrap nixpkgs-review onto PATH; callers provide it from the review job's nix profile.
  meta = {
    description = "Run nixpkgs-review and prepare review reports and artifacts";
    mainProgram = "review-helper";
  };
}
