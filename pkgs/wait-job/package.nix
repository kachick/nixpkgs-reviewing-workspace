{
  buildGo127Module,
  makeBinaryWrapper,
  lib,
  gh,
}:
buildGo127Module {
  pname = "wait-job";
  version = "0.1.0";

  __structuredAttrs = true;

  src = lib.fileset.toSource {
    root = ../../.;
    fileset = lib.fileset.unions [
      ../../go.mod
      ./.
    ];
  };

  vendorHash = null;

  subPackages = [ "pkgs/wait-job" ];

  nativeBuildInputs = [
    makeBinaryWrapper
  ];

  postInstall = ''
    wrapProgram "$out/bin/wait-job" \
      --prefix PATH : ${
        lib.makeBinPath [
          gh
        ]
      }
  '';

  env.CGO_ENABLED = "0";

  meta = {
    description = "Wait until a GitHub Actions job starts or completes";
    mainProgram = "wait-job";
  };
}
