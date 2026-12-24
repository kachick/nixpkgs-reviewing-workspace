{
  buildGo127Module,
  lib,
}:
buildGo127Module {
  pname = "setup-matrix";
  version = "0.1.0";

  __structuredAttrs = true;

  src = lib.fileset.toSource {
    root = ../../.;
    fileset = lib.fileset.unions [
      ../../go.mod
      ../../internal/shellwords
      ./.
    ];
  };

  vendorHash = null;

  subPackages = [ "pkgs/setup-matrix" ];

  env.CGO_ENABLED = "0";

  meta = {
    description = "Validate workflow inputs and generate GitHub Actions target matrices";
    mainProgram = "setup-matrix";
  };
}
